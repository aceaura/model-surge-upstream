package egress

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aceaura/model-surge-upstream/backend/apperr"
)

func ValidateFixed(p Profile) error {
	if err := validateName(p.Name); err != nil {
		return err
	}
	switch p.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return invalid("scheme", "仅支持 http、https、socks5、socks5h")
	}
	if p.Port < 1 || p.Port > 65535 {
		return invalid("port", "必须在 1–65535 范围内")
	}
	if err := validateHost(p.Host); err != nil {
		return err
	}
	if p.Password != "" && strings.TrimSpace(p.Username) == "" {
		return invalid("password", "密码须配合用户名")
	}
	return nil
}

func ValidateSubscription(s Subscription) error {
	if err := validateName(s.Name); err != nil {
		return err
	}
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return invalid("url", "必须是有效的 http 或 https URL")
	}
	if s.IntervalMinutes < 30 || s.IntervalMinutes > 10080 {
		return invalid("interval_minutes", "必须在 30–10080 分钟范围内")
	}
	return nil
}

func validateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return invalid("name", "不能为空")
	}
	if utf8.RuneCountInString(strings.TrimSpace(name)) > 64 {
		return invalid("name", "不能超过 64 个字符")
	}
	return nil
}

func validateHost(host string) error {
	if host == "" {
		return invalid("host", "不能为空")
	}
	if strings.IndexFunc(host, unicode.IsSpace) >= 0 {
		return invalid("host", "不能包含空白")
	}
	if strings.ContainsAny(host, "/?#@") || strings.Contains(host, "://") {
		return invalid("host", "不能包含 scheme、路径或 userinfo")
	}
	if strings.Contains(host, ":") {
		literal := strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
		if net.ParseIP(literal) == nil {
			return invalid("host", "IPv6 地址无效")
		}
	}
	return nil
}

func invalid(field, reason string) error {
	return apperr.New(apperr.InvalidRequest, fmt.Sprintf("%s: %s", field, reason))
}
