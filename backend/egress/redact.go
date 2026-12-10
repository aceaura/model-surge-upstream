package egress

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
)

var userinfoPattern = regexp.MustCompile(`(?i)(://)[^/@\s]+@`)

func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func RedactError(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	return RedactText(err.Error(), secrets...)
}

func RedactText(text string, secrets ...string) string {
	redacted := text
	known := map[string]struct{}{}
	for _, secret := range secrets {
		addSecret(known, secret)
		if u, err := url.Parse(secret); err == nil && u.Scheme != "" {
			addSecret(known, u.RawQuery)
			for _, values := range u.Query() {
				for _, value := range values {
					addSecret(known, value)
				}
			}
		}
	}
	ordered := make([]string, 0, len(known))
	for secret := range known {
		ordered = append(ordered, secret)
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, secret := range ordered {
		redacted = strings.ReplaceAll(redacted, secret, "***")
	}
	return userinfoPattern.ReplaceAllString(redacted, `${1}***@`)
}

func addSecret(known map[string]struct{}, secret string) {
	if secret == "" {
		return
	}
	known[secret] = struct{}{}
	for _, encoded := range []string{url.QueryEscape(secret), url.PathEscape(secret)} {
		if encoded != "" {
			known[encoded] = struct{}{}
		}
	}
}
