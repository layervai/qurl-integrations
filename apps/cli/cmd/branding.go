package main

import (
	"fmt"

	"github.com/spf13/cobra"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
)

func brandingCommands(opts *globalOpts) []*cobra.Command {
	var theme string
	logo := &cobra.Command{Use: "logo <file>", Short: "Upload a publisher logo (PNG, JPEG or WebP, up to 1 MiB)", Args: exactArgs(1)}
	tint := &cobra.Command{Use: "logo-background <color>", Short: "Set the logo background (#RRGGBB or default)", Args: exactArgs(1)}
	page := &cobra.Command{Use: "page-background <color>", Short: "Set the sign-in background (#RRGGBB or default) and optional theme", Args: exactArgs(1)}
	page.Flags().StringVar(&theme, "theme", "", "button and text colors: ocean, forest, plum or default")
	commands := []*cobra.Command{logo, tint, page}
	for _, command := range commands {
		command.Long = command.Short + ". Requires QURL_API_KEY_FILE or QURL_API_KEY with qurl:branding and qurl:write. Changes apply across eligible resources for the account."
		command.RunE = func(cmd *cobra.Command, args []string) error {
			key, err := opts.apiCredential()
			if err != nil {
				return fmt.Errorf("branding requires QURL_API_KEY_FILE or QURL_API_KEY: %w", err)
			}
			opts.warnInsecureEndpoint()
			cfg := opts.accountConfig(key, "")
			if cmd == logo {
				err = qurlapi.UploadBrandLogo(cmd.Context(), cfg, args[0])
			} else {
				color := args[0]
				if color == "default" {
					color = ""
				}
				var preset *string
				if cmd == page && cmd.Flags().Changed("theme") {
					value := theme
					if value == "default" {
						value = ""
					}
					preset = &value
				}
				err = qurlapi.SetBrandColor(cmd.Context(), cfg, cmd == tint, color, preset)
			}
			if err != nil {
				return err
			}
			return opts.printer().BrandingSaved(cmd == logo)
		}
	}
	return commands
}
