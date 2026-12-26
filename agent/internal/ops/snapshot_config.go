package ops

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"homelab-agent/internal/httpx"
	"homelab-agent/internal/safeops"
	"homelab-agent/internal/sysx"
)

const (
	SnapshotDirName = "config-snapshots"
	SnapshotKeep    = 30
	Redacted        = "<已隐藏>"
)

type SnapshotResource struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Path    string `json:"-"`
	Restore bool   `json:"restore"`
	Secret  bool   `json:"-"` // stored only with credentials removed
	// Required files exist on every gateway. Without one, there is nothing worth restoring.
	Required bool `json:"-"`
}

func DefaultSnapshotResources(caddyfilePath string) []SnapshotResource {
	return []SnapshotResource{
		{ID: "dhcp", Label: "DHCP 与本地 DNS", Path: "/etc/config/dhcp", Restore: true, Required: true},
		{ID: "sqm", Label: "SQM 队列", Path: "/etc/config/sqm", Restore: true},
		{ID: "nikki", Label: "代理内核混入配置", Path: "/etc/nikki/mixin.yaml", Restore: true},
		{ID: "firewall", Label: "防火墙", Path: "/etc/config/firewall", Required: true},
		{ID: "network", Label: "网络接口", Path: "/etc/config/network", Secret: true, Required: true},
		{ID: "wireless", Label: "无线", Path: "/etc/config/wireless", Secret: true},
		{ID: "caddy", Label: "Caddy 路由", Path: caddyfilePath},
	}
}

func SnapshotResourceByID(resources []SnapshotResource, id string) (SnapshotResource, bool) {
	for _, res := range resources {
		if res.ID == id {
			return res, true
		}
	}
	return SnapshotResource{}, false
}

var (
	SnapshotID     = regexp.MustCompile(`^\d{8}-\d{6}-[a-f0-9]{6}$`)
	uciValueLine   = regexp.MustCompile(`^(\s*(?:option|list)\s+['"]?([A-Za-z0-9_.-]+)['"]?\s+)\S.*$`)
	yamlValueLine  = regexp.MustCompile(`^(\s*(?:-\s+)?['"]?([A-Za-z0-9_.-]+)['"]?\s*:\s+)\S.*$`)
	yamlListKey    = regexp.MustCompile(`^\s*(?:-\s+)?['"]?([A-Za-z0-9_.-]+)['"]?\s*:\s*(?:#.*)?$`)
	yamlListItem   = regexp.MustCompile(`^(\s*-\s*)\S`)
	caddyAuthBlock = regexp.MustCompile(`^\s*(?:basic_auth|basicauth)\b.*\{\s*$`)
	caddyDNSLine   = regexp.MustCompile(`^(\s*(?:acme_dns|dns)\s+\S+\s+)(\S.*)$`)
	bareValueLine  = regexp.MustCompile(`^(\s*([A-Za-z0-9_.-]+)\s+)(\S.*)$`)
	leadingSpace   = regexp.MustCompile(`^\s*`)
	inlineSecret   = regexp.MustCompile(`(?i)\b((?:password|passwd|secret|token|psk|uuid|private-key|pre-shared-key)['"]?\s*:\s*)[^,}\s]+`)
	uciEnabledLine = regexp.MustCompile(`(?m)^\s*option\s+enabled\s+['"]?1['"]?\s*$`)

	ErrSnapshotDirUnavailable = errors.New("快照目录不可用")
	ErrSnapshotNoConfigs      = errors.New("没有可读取的配置")
	ErrSnapshotNotFound       = errors.New("快照不存在")
	errNotRegular             = errors.New("not a regular file")
	ErrSnapshotIncomplete     = errors.New("部分配置读取失败")
)

func secretKey(name string) bool {
	for _, part := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
		switch part {
		case "password", "passwd", "pass", "secret", "token", "psk", "key", "pin", "credential", "credentials", "username", "uuid", "privatekey", "authentication":
			return true
		}
	}
	return false
}

// RedactConfig removes credentials before storing or diffing router configs.
func RedactConfig(b []byte) []byte {
	lines := strings.Split(string(b), "\n")
	inList := false
	authDepth := 0
	for i, line := range lines {
		text := strings.TrimSpace(line)
		if authDepth > 0 {
			switch {
			case text == "" || strings.HasPrefix(text, "#"):
			case strings.HasPrefix(text, "}"):
				authDepth--
			case strings.HasSuffix(text, "{"):
				authDepth++
			default:
				lines[i] = leadingSpace.FindString(line) + Redacted
			}
			continue
		}
		if inList {
			if m := yamlListItem.FindStringSubmatch(line); m != nil {
				lines[i] = m[1] + Redacted
				continue
			}
			if text == "" || strings.HasPrefix(text, "#") {
				continue
			}
			inList = false
		}
		if caddyAuthBlock.MatchString(line) {
			authDepth = 1
			continue
		}
		if m := yamlListKey.FindStringSubmatch(line); m != nil {
			inList = secretKey(m[1])
			continue
		}
		m := uciValueLine.FindStringSubmatch(line)
		if m == nil {
			m = yamlValueLine.FindStringSubmatch(line)
		}
		if m != nil && secretKey(m[2]) {
			lines[i] = m[1] + Redacted
			continue
		}
		if m == nil {
			if c := caddyDNSLine.FindStringSubmatch(line); c != nil && c[2] != "{" {
				lines[i] = c[1] + Redacted
				continue
			}
			if c := bareValueLine.FindStringSubmatch(line); c != nil && c[3] != "{" && secretKey(c[2]) {
				lines[i] = c[1] + Redacted
				continue
			}
		}
		lines[i] = inlineSecret.ReplaceAllString(line, "${1}"+Redacted)
	}
	return []byte(strings.Join(lines, "\n"))
}

// ReadFixedFile reads a regular file without following symlinks, capped to limit bytes.
func ReadFixedFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	if info.Size() > limit {
		return nil, errors.New("not a regular file within the size limit")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("not a regular file within the size limit")
	}
	return b, nil
}

type SnapshotFile struct {
	ID       string `json:"id"`
	Bytes    int    `json:"bytes"`
	Hash     string `json:"hash"`
	Redacted bool   `json:"redacted,omitempty"`
	Data     []byte `json:"data,omitempty"`
}

type ConfigSnapshot struct {
	ID    string         `json:"id"`
	Ts    int64          `json:"ts"`
	Note  string         `json:"note,omitempty"`
	Files []SnapshotFile `json:"files"`
}

func ReadSnapshot(dir, id string) (*ConfigSnapshot, error) {
	if dir == "" || !SnapshotID.MatchString(id) {
		return nil, errors.New("invalid snapshot")
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, errors.New("invalid snapshot directory")
	}
	b, err := ReadFixedFile(filepath.Join(dir, id+".json"), 8<<20)
	if err != nil {
		return nil, err
	}
	var snap ConfigSnapshot
	if json.Unmarshal(b, &snap) != nil || snap.ID != id {
		return nil, errors.New("invalid snapshot")
	}
	return &snap, nil
}

// DeleteSnapshot removes a single restore point. The id must look like a
// snapshot name, so a crafted value cannot walk out of the snapshot directory,
// and only a regular file is removed.
func DeleteSnapshot(dir, id string) error {
	if dir == "" {
		return ErrSnapshotDirUnavailable
	}
	if !SnapshotID.MatchString(id) {
		return errors.New("invalid snapshot")
	}
	path := filepath.Join(dir, id+".json")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ErrSnapshotNotFound
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrSnapshotNotFound
		}
		return err
	}
	return nil
}

func ListSnapshots(dir string) []ConfigSnapshot {
	out := []ConfigSnapshot{}
	if dir == "" {
		return out
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		if snap, err := ReadSnapshot(dir, id); err == nil {
			for i := range snap.Files {
				snap.Files[i].Data = nil
			}
			out = append(out, *snap)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func CreateSnapshot(dir string, resources []SnapshotResource, note string) (*ConfigSnapshot, error) {
	if dir == "" {
		return nil, ErrSnapshotDirUnavailable
	}
	now := time.Now().In(cstZone)
	snap := ConfigSnapshot{ID: now.Format("20060102-150405-") + RandomHex(3), Ts: now.UnixMilli(), Note: ClipText(note, 60)}
	for _, res := range resources {
		b, err := ReadFixedFile(res.Path, safeops.MaxConfig)
		if !res.Required && (errors.Is(err, os.ErrNotExist) || errors.Is(err, errNotRegular)) {
			continue // package not installed, or a link, which is never followed
		}
		if err != nil {
			// A restore point that silently lacks a file is worse than none.
			return nil, fmt.Errorf("%w: %s: %w", ErrSnapshotIncomplete, res.Label, err)
		}
		if res.Secret {
			b = RedactConfig(b)
		}
		sum := sha256.Sum256(b)
		snap.Files = append(snap.Files, SnapshotFile{ID: res.ID, Bytes: len(b), Hash: hex.EncodeToString(sum[:8]), Redacted: res.Secret, Data: b})
	}
	if len(snap.Files) == 0 {
		return nil, ErrSnapshotNoConfigs
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, errors.New("invalid snapshot directory")
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	if err := sysx.Replace(filepath.Join(dir, snap.ID+".json"), b, 0o600, true); err != nil {
		return nil, err
	}
	all := ListSnapshots(dir)
	for _, old := range all[min(len(all), SnapshotKeep):] {
		_ = os.Remove(filepath.Join(dir, old.ID+".json"))
	}
	for i := range snap.Files {
		snap.Files[i].Data = nil
	}
	return &snap, nil
}

type DiffLine struct {
	Op   string `json:"op"` // " " | "+" | "-" | "@"
	Text string `json:"text"`
}

func DiffLines(before, after []byte) []DiffLine {
	a, b := strings.Split(strings.TrimRight(string(before), "\n"), "\n"), strings.Split(strings.TrimRight(string(after), "\n"), "\n")
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	var mid []DiffLine
	if len(ma)*len(mb) > 1_000_000 {
		for _, l := range ma {
			mid = append(mid, DiffLine{"-", l})
		}
		for _, l := range mb {
			mid = append(mid, DiffLine{"+", l})
		}
	} else {
		w := len(mb) + 1
		lcs := make([]uint16, (len(ma)+1)*w)
		for i := len(ma) - 1; i >= 0; i-- {
			for j := len(mb) - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
				} else {
					lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
				}
			}
		}
		for i, j := 0, 0; i < len(ma) || j < len(mb); {
			switch {
			case i < len(ma) && j < len(mb) && ma[i] == mb[j]:
				mid = append(mid, DiffLine{" ", ma[i]})
				i, j = i+1, j+1
			case i < len(ma) && (j == len(mb) || lcs[(i+1)*w+j] >= lcs[i*w+j+1]):
				mid = append(mid, DiffLine{"-", ma[i]})
				i++
			default:
				mid = append(mid, DiffLine{"+", mb[j]})
				j++
			}
		}
	}
	all := make([]DiffLine, 0, len(a)+len(mb))
	for _, l := range a[:pre] {
		all = append(all, DiffLine{" ", l})
	}
	all = append(all, mid...)
	for _, l := range a[len(a)-suf:] {
		all = append(all, DiffLine{" ", l})
	}
	keep := make([]bool, len(all))
	changed := false
	for i, l := range all {
		if l.Op != " " {
			changed = true
			for k := max(0, i-3); k <= min(len(all)-1, i+3); k++ {
				keep[k] = true
			}
		}
	}
	out := []DiffLine{}
	if !changed {
		return out
	}
	for i, l := range all {
		if !keep[i] {
			continue
		}
		if i > 0 && !keep[i-1] || i == 0 {
			out = append(out, DiffLine{"@", fmt.Sprintf("第 %d 行", i+1)})
		}
		if len(out) >= 2000 {
			out = append(out, DiffLine{"@", "其余差异已省略"})
			break
		}
		out = append(out, DiffLine{l.Op, clipLine(l.Text)})
	}
	return out
}

func clipLine(s string) string {
	if len(s) > 400 {
		return strings.ToValidUTF8(s[:400], "") + "…"
	}
	return s
}

type SnapshotDeps struct {
	Dir              string
	Resources        []SnapshotResource
	SnapMu           *sync.Mutex
	NikkiMu          *sync.Mutex
	UCIMu            *sync.Mutex
	Confirmed        func(r *http.Request, op, target string) bool
	ReadInitdEnabled func(service string) (bool, error)
	StageConfig      func(w http.ResponseWriter, r *http.Request, old, next safeops.Service, before, after []byte)
	RecordAudit      func(category, level, summary string, fields map[string]string)
}

func HandleSnapshots(w http.ResponseWriter, r *http.Request, d SnapshotDeps) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		if q.Get("id") == "" {
			httpx.WriteJSON(w, map[string]any{"resources": d.Resources, "snapshots": ListSnapshots(d.Dir)})
			return
		}
		res, ok := SnapshotResourceByID(d.Resources, q.Get("resource"))
		if !ok {
			httpx.WriteAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "未知配置")
			return
		}
		snap, err := ReadSnapshot(d.Dir, q.Get("id"))
		if err != nil {
			httpx.WriteAPIError(w, http.StatusNotFound, httpx.CodeNotFound, "快照不存在")
			return
		}
		var saved []byte
		found := false
		for _, f := range snap.Files {
			if f.ID == res.ID {
				saved, found = f.Data, true
			}
		}
		if !found {
			httpx.WriteAPIError(w, http.StatusNotFound, httpx.CodeNotFound, "快照中没有该配置")
			return
		}
		live, err := ReadFixedFile(res.Path, safeops.MaxConfig)
		if err != nil {
			httpx.WriteAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "无法读取当前配置")
			return
		}
		lines := DiffLines(RedactConfig(saved), RedactConfig(live))
		httpx.WriteJSON(w, map[string]any{"id": snap.ID, "resource": res.ID, "restore": res.Restore, "same": bytes.Equal(saved, live) || res.Secret && len(lines) == 0, "lines": lines})
	case http.MethodPost:
		var body struct {
			Note string `json:"note"`
		}
		_ = httpx.DecodeJSONBody(w, r, &body, 4096)
		if !d.SnapMu.TryLock() {
			WriteBusy(w, "快照正在保存")
			return
		}
		snap, err := CreateSnapshot(d.Dir, d.Resources, body.Note)
		d.SnapMu.Unlock()
		if err != nil {
			log.Printf("createSnapshot failed: %v", err)
			msg := "保存快照失败"
			switch {
			case errors.Is(err, ErrSnapshotDirUnavailable):
				msg = "快照目录不可用"
			case errors.Is(err, ErrSnapshotNoConfigs):
				msg = "没有可读取的配置"
			case errors.Is(err, ErrSnapshotIncomplete):
				msg = "部分配置读取失败，未保存还原点"
			}
			httpx.WriteAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, msg)
			return
		}
		if d.RecordAudit != nil {
			d.RecordAudit("operation", "info", "保存配置还原点", map[string]string{"id": snap.ID, "client": httpx.ClientIP(r)})
		}
		httpx.WriteJSON(w, map[string]any{"ok": true, "snapshot": snap})
	case http.MethodDelete:
		// One restore point per request: the list is short and a bulk delete
		// would be much harder to undo than to redo.
		id := r.URL.Query().Get("id")
		if !SnapshotID.MatchString(id) {
			httpx.WriteAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "无效快照")
			return
		}
		if err := DeleteSnapshot(d.Dir, id); err != nil {
			switch {
			case errors.Is(err, ErrSnapshotDirUnavailable):
				httpx.WriteAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "快照目录不可用")
			case errors.Is(err, ErrSnapshotNotFound):
				httpx.WriteAPIError(w, http.StatusNotFound, httpx.CodeNotFound, "快照不存在")
			default:
				log.Printf("deleteSnapshot %s failed: %v", id, err)
				httpx.WriteAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "删除快照失败")
			}
			return
		}
		if d.RecordAudit != nil {
			d.RecordAudit("operation", "info", "删除配置还原点", map[string]string{"id": id, "client": httpx.ClientIP(r)})
		}
		httpx.WriteJSON(w, map[string]any{"ok": true, "id": id})
	default:
		httpx.WriteAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
	}
}

func HandleSnapshotRestore(w http.ResponseWriter, r *http.Request, d SnapshotDeps) {
	if r.Method != http.MethodPost {
		httpx.WriteAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		ID       string `json:"id"`
		Resource string `json:"resource"`
	}
	if httpx.DecodeJSONBody(w, r, &body, 4096) != nil || !SnapshotID.MatchString(body.ID) {
		httpx.WriteAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "无效快照")
		return
	}
	res, ok := SnapshotResourceByID(d.Resources, body.Resource)
	if !ok {
		httpx.WriteAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "未知配置")
		return
	}
	if !res.Restore || res.Secret || res.ID == "network" || res.ID == "wireless" {
		httpx.WriteAPIError(w, http.StatusForbidden, httpx.CodeForbidden, "该配置只能比较，不能还原")
		return
	}
	if d.Confirmed == nil || !d.Confirmed(r, "snapshot.restore", body.ID+":"+res.ID) {
		httpx.WriteAPIError(w, http.StatusPreconditionRequired, httpx.CodePreconditionRequired, "还原配置需要确认")
		return
	}
	snap, err := ReadSnapshot(d.Dir, body.ID)
	if err != nil {
		httpx.WriteAPIError(w, http.StatusNotFound, httpx.CodeNotFound, "快照不存在")
		return
	}
	var after []byte
	for _, f := range snap.Files {
		if f.ID == res.ID && !f.Redacted {
			after = f.Data
		}
	}
	if len(after) == 0 || len(after) > safeops.MaxConfig {
		httpx.WriteAPIError(w, http.StatusNotFound, httpx.CodeNotFound, "快照中没有该配置")
		return
	}
	if res.ID == "nikki" {
		d.NikkiMu.Lock()
		defer d.NikkiMu.Unlock()
	} else {
		d.UCIMu.Lock()
		defer d.UCIMu.Unlock()
	}
	if info, err := os.Lstat(res.Path); err != nil || !info.Mode().IsRegular() {
		httpx.WriteAPIError(w, http.StatusConflict, httpx.CodeConflict, "当前配置不是普通文件，已拒绝")
		return
	}
	before, err := safeops.Read(res.Path, safeops.MaxConfig)
	if err != nil {
		httpx.WriteAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "无法读取当前配置")
		return
	}
	if bytes.Equal(before, after) {
		httpx.WriteJSON(w, map[string]any{"ok": true, "unchanged": true})
		return
	}
	old, next := safeops.Service{Name: res.ID}, safeops.Service{Name: res.ID}
	if res.ID == "sqm" {
		boot, err := d.ReadInitdEnabled("sqm")
		if err != nil {
			httpx.WriteAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "无法确认 SQM 启动状态")
			return
		}
		old.Boot, old.Active = boot, uciEnabledLine.Match(before)
		next.Boot, next.Active = uciEnabledLine.Match(after), uciEnabledLine.Match(after)
	}
	d.StageConfig(w, r, old, next, before, after)
}
