package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func sanitizeNikkiRule(raw string) (string, error) {
	r := strings.TrimSpace(raw)
	if r == "" {
		return "", nil
	}
	if strings.ContainsAny(r, "\r\n\x00") {
		return "", fmt.Errorf("rule contains control characters")
	}
	if !strings.Contains(r, ",") {
		return "", fmt.Errorf("invalid rule format (expected TYPE,VALUE,POLICY): %s", r)
	}
	return r, nil
}

func formatYamlScalar(s string) string {
	// Quote if it contains YAML-significant punctuation or leading/trailing markers
	if strings.ContainsAny(s, ":{}[]#&*!|>'\"%@`") {
		escaped := strings.ReplaceAll(s, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		return `"` + escaped + `"`
	}
	return s
}

func isNikkiRulesHeader(trim string) bool {
	if trim == "nikki-rules:" || trim == "nikki-rules: []" || trim == "nikki-rules:[]" {
		return true
	}
	return strings.HasPrefix(trim, "nikki-rules:") && (strings.Contains(trim, "#") || strings.TrimSpace(strings.TrimPrefix(trim, "nikki-rules:")) == "[]")
}

func ReadNikkiCustomRulesWithVersion() ([]string, string, error) {
	b, err := os.ReadFile("/etc/nikki/mixin.yaml")
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(b)
	ver := hex.EncodeToString(sum[:8])
	var rules []string
	inRules := false
	for _, line := range strings.Split(string(b), "\n") {
		trim := strings.TrimSpace(line)
		if isNikkiRulesHeader(trim) {
			inRules = true
			continue
		}
		if inRules {
			if strings.HasPrefix(trim, "- ") {
				val := strings.TrimSpace(strings.TrimPrefix(trim, "- "))
				if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
					if unq, err := strconv.Unquote(val); err == nil {
						val = unq
					} else {
						val = val[1 : len(val)-1]
					}
				} else if idx := strings.Index(val, " #"); idx != -1 {
					val = strings.TrimSpace(val[:idx])
				}
				rules = append(rules, val)
			} else if trim != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
				inRules = false
			}
		}
	}
	if rules == nil {
		rules = []string{}
	}
	return rules, ver, nil
}

func RenderNikkiRules(origBytes []byte, rules []string, expectedVersion string) ([]byte, error) {
	clean := make([]string, 0, len(rules))
	for _, raw := range rules {
		r, err := sanitizeNikkiRule(raw)
		if err != nil {
			return nil, err
		}
		if r != "" {
			clean = append(clean, r)
		}
	}
	if strings.TrimSpace(expectedVersion) == "" {
		return nil, fmt.Errorf("missing required rules version (reload rules first)")
	}
	sum := sha256.Sum256(origBytes)
	curVer := hex.EncodeToString(sum[:8])
	if curVer != expectedVersion {
		return origBytes, fmt.Errorf("CONFLICT: 规则已被其他窗口修改，请刷新后重试")
	}
	lines := strings.Split(string(origBytes), "\n")
	var out []string
	inRules := false
	replaced := false
	emitBlock := func() {
		if len(clean) == 0 {
			out = append(out, "nikki-rules: []")
			return
		}
		out = append(out, "nikki-rules:")
		for _, r := range clean {
			out = append(out, "  - "+formatYamlScalar(r))
		}
	}
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if !inRules && isNikkiRulesHeader(trim) {
			inRules = true
			replaced = true
			emitBlock()
			continue
		}
		if inRules {
			isIndented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
			if trim == "" || isIndented || strings.HasPrefix(trim, "- ") {
				continue
			}
			inRules = false
		}
		out = append(out, line)
	}
	if !replaced {
		if len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, "")
		}
		emitBlock()
	}
	newContent := strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
	return []byte(newContent), nil
}

// ReadNikkiMixedProxyURL resolves the local mixed HTTP proxy used by the speed
// tests. The running core's own config wins (it carries both the real port and
// the `authentication:` pair), Nikki's UCI is the fallback, and the historical
// 127.0.0.1:7890 default is last.
func ReadNikkiMixedProxyURL() (*url.URL, error) {
	if u, err := readRunningCoreProxyURL(); err == nil && u != nil {
		if u.User == nil && proxyNeedsAuth(u.Host) {
			return nil, fmt.Errorf("本地代理 %s 要求认证（HTTP 407），但未从代理内核配置读取到账号密码", u.Host)
		}
		return u, nil
	}
	port := "7890"
	if b, err := CmdOutputTimeout(3*time.Second, "uci", "-q", "get", "nikki.mixin.mixed_port"); err == nil {
		if p := strings.TrimSpace(string(b)); p != "" {
			port = p
		}
	}
	if pNum, err := strconv.Atoi(port); err != nil || pNum < 1 || pNum > 65535 {
		return nil, fmt.Errorf("invalid nikki mixed_port: %q", port)
	}
	user := ""
	pass := ""
	if b, err := CmdOutputTimeout(3*time.Second, "uci", "-q", "get", "nikki.@authentication[0].username"); err == nil {
		user = strings.TrimSpace(string(b))
	}
	if b, err := CmdOutputTimeout(3*time.Second, "uci", "-q", "get", "nikki.@authentication[0].password"); err == nil {
		pass = strings.TrimSpace(string(b))
	}
	u := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort("127.0.0.1", port),
	}
	if user != "" && pass != "" {
		u.User = url.UserPassword(user, pass)
	} else if proxyNeedsAuth(u.Host) {
		return nil, fmt.Errorf("本地代理 %s 要求认证（HTTP 407），但未读取到账号密码", u.Host)
	}
	return u, nil
}
