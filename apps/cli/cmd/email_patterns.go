package main

import (
	"errors"
	"strings"

	"github.com/layervai/qurl-go/qurl"
)

const emailPatternHelp = "exact domain or comma-separated patterns, e.g. *@example.org,*@example.net,guest@example.com"

// Reserve explicit wildcard input for domains. Keep mailbox local parts intact.
func parseEmailPatterns(raw string) (primary string, entries []string, err error) {
	if !strings.Contains(raw, ",") && !strings.Contains(raw, "@") {
		return raw, nil, nil
	}
	p := qurl.ConsumerAccessPolicy{Mode: "email_domain", Version: 1}
	for _, part := range strings.Split(raw, ",") {
		entry := strings.TrimSpace(part)
		local, host, ok := strings.Cut(entry, "@")
		if !ok || local == "" || host == "" || strings.Contains(host, "@") {
			return "", nil, errors.New("--email-domain entries must be *@domain or name@domain")
		}
		host = strings.ToLower(host)
		if local == "*" {
			if p.EmailDomain == "" {
				p.EmailDomain = host
				continue
			}
			local = ""
		}
		p.AllowedEmails = append(p.AllowedEmails, local+"@"+host)
	}
	if p.Validate() != nil {
		return "", nil, errors.New("--email-domain requires at least one *@domain, exact domains and no duplicate entries")
	}
	return p.EmailDomain, p.AllowedEmails, nil
}
