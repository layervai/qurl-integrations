package main

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/spf13/cobra"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

const brandDefault = "default"

func brandingCommands(opts *globalOpts) []*cobra.Command {
	// TODO(upstream-contract): PublisherPageBackground and PublisherLogoBackground in qurl-service.
	var theme string
	logo := &cobra.Command{Use: "logo <file>", Short: "Upload a publisher logo (PNG, JPEG or WebP, up to 1 MiB)", Args: exactArgs(1)}
	tint := &cobra.Command{Use: "logo-background <color>", Short: "Set the logo background (#RRGGBB or default)", Args: exactArgs(1)}
	page := &cobra.Command{Use: "page-background <color>", Short: "Set the sign-in background (#RRGGBB or default) and optional theme", Args: exactArgs(1)}
	page.Flags().StringVar(&theme, "theme", "", "keep the current background by passing its value; button and text colors: ocean, forest, plum or default")
	commands := make([]*cobra.Command, 0, 4)
	commands = append(commands, logo, tint, page)
	for _, command := range commands {
		command.Long = command.Short + ". Requires QURL_API_KEY_FILE or QURL_API_KEY with qurl:branding and qurl:write. Changes apply across eligible resources for the account."
		command.RunE = func(cmd *cobra.Command, args []string) error {
			return runBranding(cmd, opts, args[0], theme, cmd == logo, cmd == tint)
		}
	}
	show := &cobra.Command{Use: "branding", Short: "Show the logo status and colors (requires qurl:read)", Args: noArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		key, err := opts.apiCredential()
		if err != nil {
			return fmt.Errorf("branding requires QURL_API_KEY_FILE or QURL_API_KEY: %w", err)
		}
		opts.warnInsecureEndpoint()
		b, err := qurlapi.ReadBranding(cmd.Context(), opts.accountConfig(key, ""))
		if err != nil {
			return err
		}
		return opts.printer().Branding(b)
	}}
	return append(commands, show)
}

func brandTheme(name string) (*string, error) {
	switch name {
	case "ocean", "forest", "plum":
	case brandDefault:
		name = ""
	default:
		return nil, exitcode.UsageError(errors.New("choose ocean, forest, plum or default for --theme"))
	}
	return &name, nil
}

var brandColorPattern = regexp.MustCompile("^#[0-9a-fA-F]{6}$")

func runBranding(cmd *cobra.Command, opts *globalOpts, arg, theme string, upload, logoColor bool) error {
	var preset *string
	if !upload {
		if arg != brandDefault && !brandColorPattern.MatchString(arg) {
			return exitcode.UsageError(errors.New("choose a color such as '#183450' or default"))
		}
		if cmd.Flags().Changed("theme") {
			var err error
			preset, err = brandTheme(theme)
			if err != nil {
				return err
			}
		}
	}
	key, err := opts.apiCredential()
	if err != nil {
		return fmt.Errorf("branding requires QURL_API_KEY_FILE or QURL_API_KEY: %w", err)
	}
	opts.warnInsecureEndpoint()
	cfg := opts.accountConfig(key, "")
	if upload {
		err = qurlapi.UploadBrandLogo(cmd.Context(), cfg, arg)
	} else {
		color := arg
		if color == brandDefault {
			color = ""
		}
		err = qurlapi.SetBrandColor(cmd.Context(), cfg, logoColor, color, preset)
	}
	if err != nil {
		return err
	}
	return opts.printer().BrandingSaved(upload)
}
