package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"homelab-agent/internal/sysx"
	"log"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *Agent) aliasFile() string        { return filepath.Join(a.life.cfg.DataDir, "aliases.json") }
func speedTestFilePath(dir string) string { return filepath.Join(dir, "speedtest.json") }
func speedHistoryFilePath(dir string) string {
	return filepath.Join(dir, "speed-history.json")
}
func floorplanPinsFilePath(dir string) string {
	return filepath.Join(dir, "floorplan-pins.json")
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return sysx.Replace(path, data, perm, false)
}

func loadSpeedHistoryStrict(a *Agent) ([]SpeedHistoryItem, error) {
	b, err := os.ReadFile(speedHistoryFilePath(a.life.cfg.DataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return []SpeedHistoryItem{}, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return []SpeedHistoryItem{}, nil
	}
	var list []SpeedHistoryItem
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("corrupted speed-history.json: %w", err)
	}
	if list == nil {
		list = []SpeedHistoryItem{}
	}
	return list, nil
}

// The history answers "how has the line behaved lately", so it is a short
// rolling window, not an archive.
const speedHistoryLimit = 10

func saveSpeedHistory(a *Agent, list []SpeedHistoryItem) ([]SpeedHistoryItem, error) {
	if len(list) > speedHistoryLimit {
		list = list[:speedHistoryLimit]
	}
	b, err := json.Marshal(list)
	if err != nil {
		return list, err
	}
	if err := atomicWriteFile(speedHistoryFilePath(a.life.cfg.DataDir), b, 0o644); err != nil {
		return list, err
	}
	(dbBridge{a}).syncSpeedHistoryToDB(list)
	return list, nil
}

func (a *Agent) appendSpeedHistory(item SpeedHistoryItem) ([]SpeedHistoryItem, error) {
	a.ops.mu.Lock()
	defer a.ops.mu.Unlock()
	list, err := loadSpeedHistoryStrict(a)
	if err != nil {
		return nil, err
	}
	now := time.Now().In(cstZone)
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	item.ID = fmt.Sprintf("sp-%d-%s", now.UnixMilli(), hex.EncodeToString(rnd[:]))
	item.TsMs = now.UnixMilli()
	item.Timestamp = now.Format("2006-01-02 15:04:05")
	list = append([]SpeedHistoryItem{item}, list...)
	return saveSpeedHistory(a, list)
}

// Model labels are local installation data. Editing an alias must never change
// the hardware identity, even if a different device later inherits the IP.
func loadClientModels(dir string) map[string]string {
	b, err := os.ReadFile(filepath.Join(dir, "client-models.json"))
	if err != nil {
		return nil
	}
	var byMAC map[string]string
	if json.Unmarshal(b, &byMAC) != nil {
		return nil
	}
	models := make(map[string]string, len(byMAC))
	for key, label := range byMAC {
		if mac, err := net.ParseMAC(key); err == nil && len(mac) == 6 {
			models[strings.ToUpper(mac.String())] = strings.TrimSpace(label)
		}
	}
	return models
}

func (a *Agent) loadAliases() {
	path := a.aliasFile()
	b, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("loadAliases read failed (%s): %v", path, err)
			a.clients.aliasesCorrupt.Store(true)
			if a.life.ctx != nil {
				a.recordAudit("operation", "warn", "读取设备别名文件失败，已锁定写入以防数据丢失", map[string]string{"reason": "read_failed"})
			}
		}
		return
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return
	}
	var loaded map[string]string
	if err := json.Unmarshal(b, &loaded); err != nil {
		backup := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
		if rerr := os.Rename(path, backup); rerr != nil {
			log.Printf("aliases.json corrupt (%v) and backup rename failed (%s): %v", err, backup, rerr)
		} else {
			log.Printf("aliases.json corrupt (%v), backed up to %s", err, backup)
		}
		a.clients.aliasesCorrupt.Store(true)
		a.recordAudit("operation", "warn", "设备别名文件损坏，已备份并锁定写入", map[string]string{
			"backup": filepath.Base(backup),
			"reason": "parse_failed",
		})
		return
	}
	if loaded == nil {
		loaded = make(map[string]string)
	}
	a.clients.mu.Lock()
	a.clients.aliases = loaded
	a.clients.mu.Unlock()
	a.clients.aliasesCorrupt.Store(false)
}

// setClientAlias serializes the entire read-modify-write, without holding
// the client-identity mutex over file I/O or waiting for the SQLite writer.
func (a *Agent) setClientAlias(mac, alias string) error {
	a.clients.aliasMu.Lock()
	defer a.clients.aliasMu.Unlock()

	if a.clients.aliasesCorrupt.Load() {
		return errors.New("aliases.json 已损坏并备份，为防止覆盖历史别名已拒绝写入")
	}

	a.clients.mu.Lock()
	next := maps.Clone(a.clients.aliases)
	a.clients.mu.Unlock()
	if next == nil {
		next = make(map[string]string)
	}
	if alias == "" {
		delete(next, mac)
	} else {
		next[mac] = alias
	}
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWriteFile(a.aliasFile(), b, 0o644); err != nil {
		return err
	}
	a.clients.mu.Lock()
	a.clients.aliases = next
	a.clients.mu.Unlock()
	(dbBridge{a}).syncAliasToDB(mac, alias)
	return nil
}

func loadSpeedTest(a *Agent) SpeedTestResult {
	var res SpeedTestResult
	path := speedTestFilePath(a.life.cfg.DataDir)
	b, err := os.ReadFile(path)
	if err == nil {
		if uerr := json.Unmarshal(b, &res); uerr != nil {
			log.Printf("loadSpeedTest parse failed (%s): %v", path, uerr)
		}
	} else if !os.IsNotExist(err) {
		log.Printf("loadSpeedTest read failed (%s): %v", path, err)
	}
	return res
}

func saveSpeedTest(a *Agent, res SpeedTestResult) {
	if a.life.cfg.DataDir == "" {
		return
	}
	if err := os.MkdirAll(a.life.cfg.DataDir, 0o755); err != nil {
		log.Printf("saveSpeedTest mkdir failed (%s): %v", a.life.cfg.DataDir, err)
		return
	}
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		log.Printf("saveSpeedTest marshal failed: %v", err)
		return
	}
	path := speedTestFilePath(a.life.cfg.DataDir)
	if err := atomicWriteFile(path, b, 0o644); err != nil {
		log.Printf("saveSpeedTest write failed (%s): %v", path, err)
	}
}
