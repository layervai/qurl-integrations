package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	"github.com/layervai/qurl-integrations/apps/cli/internal/cridux"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

const domainList = "list"

func domainsCmd(opts *globalOpts) *cobra.Command {
	root := &cobra.Command{Use: "domains", Short: "Manage custom domains and sign-in hostnames with an account API key",
		Long: "Set QURL_API_KEY_FILE or QURL_API_KEY for each domains command. Use map for resource links and sign-in for the access page.",
		Example: `  qurl domains add app.example.com
  qurl domains verify app.example.com
  qurl domains map app.example.com <CRID>
  qurl domains get app.example.com -o json
  qurl domains sign-in app.example.com <CRID> --prefix login`}
	var prefix, cursor string
	var yes bool
	list := &cobra.Command{Use: domainList, Short: "List one page of domains", Args: noArgs}
	list.Flags().StringVar(&cursor, "cursor", "", "continue from next_cursor")
	signin := &cobra.Command{Use: "sign-in <domain> <CRID>", Short: "Choose the resource for a custom sign-in page", Args: cobra.ExactArgs(2)}
	signin.Flags().StringVar(&prefix, "prefix", "", "DNS label or @ for the registered hostname (default: service selection)")
	mapping := &cobra.Command{Use: "map <domain> <CRID>", Short: "Set the verified domain for an existing resource", Args: cobra.ExactArgs(2)}
	unmap := &cobra.Command{Use: "unmap <CRID>", Short: "Clear the resource domain without deleting its registration", Args: cobra.ExactArgs(1)}
	for _, sub := range []*cobra.Command{mapping, unmap, signin} {
		sub.Flags().BoolVar(&yes, "yes", false, "allow a test CRID on the production endpoint")
	}
	root.AddCommand(list, mapping, unmap, signin,
		&cobra.Command{Use: "get <domain>", Short: "Show status, DNS records and eligible sign-in resources", Args: cobra.ExactArgs(1)},
		&cobra.Command{Use: "add <domain>", Short: "Register a hostname and show DNS records", Args: cobra.ExactArgs(1)},
		&cobra.Command{Use: "verify <domain>", Short: "Check DNS and show current status", Args: cobra.ExactArgs(1)})
	for _, sub := range root.Commands() {
		validate := sub.Args
		sub.Args = func(cmd *cobra.Command, args []string) error {
			if err := validate(cmd, args); err != nil {
				return exitcode.UsageError(err)
			}
			return nil
		}
		sub.RunE = func(cmd *cobra.Command, args []string) error {
			var name, id string
			if cmd != list && cmd != unmap {
				name = strings.ToLower(args[0])
				if !qurlapi.ValidDomain(name) {
					return exitcode.UsageError(errors.New("enter a DNS hostname without a scheme, path or port"))
				}
			}
			if cmd == signin && cmd.Flags().Changed("prefix") && prefix != "@" && (strings.Contains(prefix, ".") || !qurlapi.ValidDomain(prefix+"."+name)) {
				return exitcode.UsageError(errors.New("use a lowercase DNS label or @ for --prefix"))
			}
			if cmd == signin || cmd == mapping || cmd == unmap {
				id = args[len(args)-1]
				assessment, err := cridux.Assess(id)
				if err != nil {
					return err
				}
				if err := applyCRIDGuards(opts.printer(), assessment, opts.productionEndpoint(), yes); err != nil {
					return err
				}
			}
			return runDomainCommand(cmd, opts, name, id, prefix, cursor)
		}
	}
	return root
}

func runDomainCommand(cmd *cobra.Command, opts *globalOpts, name, id, prefix, cursor string) error {
	key, err := opts.apiCredential()
	if err != nil {
		return fmt.Errorf("domains requires QURL_API_KEY_FILE or QURL_API_KEY: %w", err)
	}
	opts.warnInsecureEndpoint()
	api, err := qurlapi.NewDomains(opts.accountConfig(key, ""))
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	printer := opts.printer()
	var result *qurlapi.Domain
	switch cmd.Name() {
	case domainList:
		page, err := api.List(ctx, cursor)
		if err != nil {
			return err
		}
		return printer.Domains(page)
	case "map", "unmap":
		saved, err := api.Map(ctx, id, name)
		if err != nil {
			return err
		}
		return printer.DomainMapping(saved)
	case "add":
		result, err = api.Add(ctx, name)
	case "get":
		result, err = api.Get(ctx, name)
	case "verify", "sign-in":
		result, err = api.Verify(ctx, name, id, prefix)
	default:
		return errors.New("unknown domain command")
	}
	if err != nil {
		return err
	}
	return printer.Domain(result)
}
