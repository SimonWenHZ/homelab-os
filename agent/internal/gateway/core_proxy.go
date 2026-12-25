package gateway

import (
	"bufio"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The speed tests must reach the internet through the proxy core that is
// actually running on this router. Nikki exposes its mixed port through UCI,
// OpenClash and other mihomo wrappers only keep it in the YAML they launch with
// (`clash -f /etc/openclash/<profile>.yaml`). Reading that file is what makes a
// core guarded by `authentication:` usable: without the credentials every
// CONNECT is answered with 407 and the benchmark silently reads zero bytes.

// coreConfigCandidates are the argument names mihomo forks use for their config.
// The first existing value wins.
func coreConfigFromCmdline(cmdline []byte) string {
	fields := strings.FieldsFunc(string(cmdline), func(r rune) bool { return r == 0 })
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "-f", "-config", "--config", "-c":
			if i+1 < len(fields) {
				return strings.TrimSpace(fields[i+1])
			}
		}
	}
	return ""
}

// runningCoreConfigPath locates the config file of the running proxy core.
func runningCoreConfigPath() string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return ""
	}
	for _, e := range entries {
		name := e.Name()
		if name == "" || name[0] < '0' || name[0] > '9' {
			continue
		}
		cmdline, err := os.ReadFile(filepath.Join("/proc", name, "cmdline"))
		if err != nil || len(cmdline) == 0 {
			continue
		}
		exe := string(cmdline)
		if i := strings.IndexByte(exe, 0); i >= 0 {
			exe = exe[:i]
		}
		base := strings.ToLower(filepath.Base(exe))
		if !strings.Contains(base, "clash") && !strings.Contains(base, "mihomo") && !strings.Contains(base, "nikki") {
			continue
		}
		cfg := coreConfigFromCmdline(cmdline)
		if cfg == "" {
			continue
		}
		if st, err := os.Stat(cfg); err != nil || st.IsDir() {
			continue
		}
		return cfg
	}
	return ""
}

// parseCoreProxySettings extracts the mixed port and the first authentication
// pair from a mihomo style config. It is a deliberately small line scanner: the
// file can be megabytes long and only two scalars are needed.
func parseCoreProxySettings(raw string) (port int, user, pass string) {
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	inAuth := false
	plainPort := 0
	mixedPort := 0
	for sc.Scan() {
		line := sc.Text()
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		// List entries stay at column 0 in a valid YAML block sequence, so the
		// "- user:pass" form has to be recognised before the indent check.
		if inAuth && strings.HasPrefix(trim, "- ") {
			if user == "" && pass == "" {
				entry := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trim, "- ")))
				if i := strings.IndexByte(entry, ':'); i > 0 {
					user = strings.TrimSpace(entry[:i])
					pass = strings.TrimSpace(entry[i+1:])
				}
			}
			continue
		}
		if !indented {
			inAuth = trim == "authentication:"
			if inAuth {
				continue
			}
			if user == "" && pass == "" {
				switch {
				case strings.HasPrefix(trim, "mixed-port:"):
					mixedPort = parseYAMLPort(strings.TrimSpace(strings.TrimPrefix(trim, "mixed-port:")))
				case strings.HasPrefix(trim, "port:"):
					plainPort = parseYAMLPort(strings.TrimSpace(strings.TrimPrefix(trim, "port:")))
				}
			}
			continue
		}
		if !inAuth || user != "" || pass != "" {
			continue
		}
		if !strings.HasPrefix(trim, "- ") {
			continue
		}
		entry := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trim, "- ")))
		if i := strings.IndexByte(entry, ':'); i > 0 {
			user = strings.TrimSpace(entry[:i])
			pass = strings.TrimSpace(entry[i+1:])
		}
	}
	switch {
	case mixedPort > 0:
		port = mixedPort
	default:
		port = plainPort
	}
	return port, user, pass
}

func parseYAMLPort(raw string) int {
	raw = unquoteYAML(raw)
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

func unquoteYAML(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// readRunningCoreProxyURL resolves the local HTTP proxy from the running core's
// own config file.
func readRunningCoreProxyURL() (*url.URL, error) {
	cfg := runningCoreConfigPath()
	if cfg == "" {
		return nil, fmt.Errorf("找不到正在运行的代理内核配置文件")
	}
	raw, err := os.ReadFile(cfg)
	if err != nil {
		return nil, err
	}
	port, user, pass := parseCoreProxySettings(string(raw))
	if port == 0 {
		return nil, fmt.Errorf("代理内核配置 %s 未声明 mixed-port/port", filepath.Base(cfg))
	}
	u := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
	}
	if user != "" && pass != "" {
		u.User = url.UserPassword(user, pass)
	}
	return u, nil
}

// proxyNeedsAuth issues one anonymous CONNECT to see whether the local proxy
// rejects unauthenticated clients. It is only called when no credentials were
// found, so a plain "0 bytes downloaded" turns into an actionable message.
func proxyNeedsAuth(hostPort string) bool {
	conn, err := net.DialTimeout("tcp", hostPort, 1500*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2500 * time.Millisecond))
	req := "CONNECT speed.cloudflare.com:443 HTTP/1.1\r\nHost: speed.cloudflare.com:443\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return false
	}
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil && n == 0 {
		return false
	}
	line := string(buf[:n])
	return strings.Contains(line, " 407")
}
