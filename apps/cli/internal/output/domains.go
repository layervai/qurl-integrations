package output

import (
	"fmt"
	"strconv"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
)

// Domains lists domain names and statuses.
func (p *Printer) Domains(page *qurlapi.DomainPage) error {
	if p.format == FormatJSON {
		return p.writeJSON(page)
	}
	if len(page.Domains) == 0 && !p.quiet {
		p.Notef("No custom domains")
	}
	for _, item := range page.Domains {
		line := item.Domain
		if !p.quiet {
			line += "\t" + safeDomainText(item.Status)
		}
		if _, err := fmt.Fprintln(p.out, line); err != nil {
			return err
		}
	}
	if page.Cursor != "" && !p.quiet {
		p.Notef("Next page: qurl domains list --cursor %q", page.Cursor)
	}
	return nil
}

func safeDomainText(s string) string {
	quoted := strconv.Quote(s)
	return quoted[1 : len(quoted)-1]
}

// Domain shows DNS instructions and the sign-in destination.
func (p *Printer) Domain(d *qurlapi.Domain) error {
	if p.format == FormatJSON {
		return p.writeJSON(d)
	}
	if p.quiet {
		_, err := fmt.Fprintln(p.out, d.Domain)
		return err
	}
	w := errWriter{w: p.out}
	w.printf("%s\t%s\n", d.Domain, safeDomainText(d.Status))
	records := func(rows []qurlapi.DNSRecord) {
		for _, r := range rows {
			w.printf("%s\t%s\t%s\n", safeDomainText(r.Type), safeDomainText(r.Name), safeDomainText(r.Value))
		}
	}
	records(d.Records)
	if c := d.Checks; c != nil {
		w.printf("DNS checks: TXT=%t ACME=%t routing=%t\n", c.TXT.Verified, c.ACME.Verified, c.Routing.Verified)
	}
	if a := d.Entrance; a != nil {
		w.printf("Sign-in: %s\t%s\t%s\tready=%t\tprefix_editable=%t\n", safeDomainText(a.Hostname), safeDomainText(a.Status), safeDomainText(a.CRID), a.Ready, a.Editable)
		records(a.Records)
		for _, r := range a.Resources {
			w.printf("Eligible: %s\tsupports_apex=%t\n", safeDomainText(r.CRID), r.Apex)
		}
	}
	return w.err
}

// DomainMapping shows the confirmed resource mapping.
func (p *Printer) DomainMapping(m *qurlapi.DomainMapping) error {
	if p.format == FormatJSON {
		return p.writeJSON(m)
	}
	line := m.CRID
	if !p.quiet {
		if m.Domain == "" {
			line += "\t(unmapped)"
		} else {
			line += "\t" + m.Domain
		}
	}
	_, err := fmt.Fprintln(p.out, line)
	return err
}
