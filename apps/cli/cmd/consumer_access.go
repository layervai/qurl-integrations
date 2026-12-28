package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/layervai/qurl-go/qurl"
	"github.com/spf13/cobra"

	"github.com/layervai/qurl-integrations/apps/cli/internal/accessrules"
	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	"github.com/layervai/qurl-integrations/apps/cli/internal/cridux"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

func consumerAccessCmd(opts *globalOpts) *cobra.Command {
	var email, emailDomain, mode, contract, cursor, kind, credentialID, key, entitlement, expiry, ruleSelector, ruleFile string
	var version, creditPrice int64
	var stripeAccount, stripePrice string
	var paymentAccessSeconds int64
	var yes, requirePasskey bool
	allowed := map[string][]string{
		consumerInvite: {"email"}, consumerListInvitations: {consumerCursor}, consumerListGrants: {consumerCursor},
		consumerResend: {consumerVersion}, consumerRevokeInvitation: {consumerVersion}, consumerDeny: {consumerVersion}, consumerRevokeGrant: {consumerVersion},
		consumerConfigure: {requirePasskeyFlag, modeFlag, consumerEmailDomainFlag, consumerContract, consumerVersion, ruleFlag, ruleFileFlag, stripeAccountFlag, stripePriceFlag, paymentAccessSecondsFlag, creditPriceFlag},
		consumerApprove:   {consumerVersion, "credential-kind", "credential-id", "credential-key", "entitlement", "expires-at"},
	}
	cmd := &cobra.Command{
		Use: "access <action> <CRID> [<decision-id>]", Short: "Manage private invitations and consumer access",
		Long: `Manage private CRID access as its publisher.
Actions: invite, list_invitations, list_grants, resend, revoke_invitation,
approve, deny, revoke_grant, configure.
Read the version from a listing before a decision. Use --version with that
version. The first policy on an existing resource uses --version 0.
A key opt-in uses decision-id new and --version 0. An approval or key opt-in
lasts as long as the resource's policy says (Approvals last); the service sets
its end. --expires-at may end it sooner, never later. Manual contracts require
a trusted publisher entitlement receipt and expiry.
For a Stripe payment policy, the service verifies payment and grants access;
manual approval is unavailable. LayerV collects 3%, including renewals.
Mailbox verification proves email control, not legal identity.
If a contract notification is pending, repeat the same receipt, expiry and version.
A removal is complete only when connection cleanup says complete. If pending,
repeat the same removal and version. Invitations send email on your request.
Use --access when you publish to choose the initial policy.
Set a credit price with "qurl access configure <CRID> --credit-price 2".
The CLI reads the current policy version unless you pass --version.
Changing the policy can end access granted under the previous version.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.RangeArgs(2, 3)(cmd, args); err != nil {
				return exitcode.UsageError(err)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			input := consumerAccessInput{requirePasskey: requirePasskey, stripeAccount: stripeAccount, stripePrice: stripePrice, paymentAccessSeconds: paymentAccessSeconds, action: args[0], email: email, mode: mode, emailDomain: emailDomain, contract: contract, cursor: cursor, version: version, kind: kind, credentialID: credentialID, key: key, entitlement: entitlement, expiry: expiry}
			if len(args) == 3 {
				input.decision = args[2]
			}
			if err := validateRuleSelectionFlags(cmd); err != nil {
				return err
			}
			if err := validateConsumerActionFlags(cmd, input.action, allowed); err != nil {
				return err
			}
			if cmd.Flags().Changed(creditPriceFlag) {
				return opts.configureCreditPrice(cmd, args, creditPrice, version, yes)
			}
			if err := opts.prepareConsumerAccess(cmd, &input, ruleSelector, ruleFile); err != nil {
				return err
			}
			assessment, err := cridux.Assess(args[1])
			if err != nil {
				return err
			}
			if input.action == consumerListInvitations || input.action == consumerListGrants {
				err = requireCRID(assessment)
			} else {
				err = applyCRIDGuards(opts.printer(), assessment, opts.productionEndpoint(), yes)
			}
			if err != nil {
				return err
			}
			client, err := opts.newClient(cmd.Context())
			if err != nil {
				return err
			}
			if err := preserveConsumerPasskeyRequirement(cmd.Context(), client, assessment.Input, &input, cmd.Flags().Changed(requirePasskeyFlag)); err != nil {
				return err
			}
			if err := completeRulePayment(cmd.Context(), client, input.policy); err != nil {
				return err
			}
			result, err := executeConsumerAction(cmd.Context(), client.ConsumerManagement(), assessment.Input, &input)
			if err != nil {
				return err
			}
			return opts.printer().ConsumerManagement(result)
		},
	}
	cmd.Flags().Int64Var(&creditPrice, creditPriceFlag, 0, "price in credits for one hour of access (1–10)")
	cmd.Flags().StringVar(&ruleSelector, ruleFlag, "", "saved private access rule ID or exact name")
	cmd.Flags().StringVar(&ruleFile, ruleFileFlag, "", "use - to apply the private rule snapshot from standard input")
	cmd.Flags().StringVar(&stripeAccount, stripeAccountFlag, "", "connected publisher Stripe account")
	cmd.Flags().StringVar(&stripePrice, stripePriceFlag, "", "Stripe price for paid contract access; LayerV collects 3%")
	cmd.Flags().Int64Var(&paymentAccessSeconds, paymentAccessSecondsFlag, 0, "one-time access duration; zero lasts for the resource lifetime; subscriptions require zero")
	cmd.Flags().BoolVar(&requirePasskey, requirePasskeyFlag, false, "email access: require a passkey after email verification")
	cmd.Flags().StringVar(&emailDomain, consumerEmailDomainFlag, "", emailPatternHelp)
	cmd.Flags().StringVar(&email, "email", "", "email address for an invitation")
	cmd.Flags().StringVar(&mode, modeFlag, "", "private access policy")
	cmd.Flags().StringVar(&contract, consumerContract, "", "publisher contract identifier")
	cmd.Flags().StringVar(&cursor, consumerCursor, "", "next page cursor from a listing")
	cmd.Flags().Int64Var(&version, consumerVersion, -1, "current policy or decision version")
	cmd.Flags().StringVar(&kind, "credential-kind", "", "passkey or device for a key opt-in")
	cmd.Flags().StringVar(&credentialID, "credential-id", "", "credential id for a key opt-in")
	cmd.Flags().StringVar(&key, "credential-key", "", "public credential key for a key opt-in")
	cmd.Flags().StringVar(&entitlement, "entitlement", "", "trusted publisher entitlement receipt")
	cmd.Flags().StringVar(&expiry, "expires-at", "", "when the approval ends, as an RFC 3339 time (default: the policy's Approvals last; required with --entitlement)")
	cmd.Flags().BoolVar(&yes, "yes", false, "allow changes to a test CRID on a production endpoint")
	return cmd
}

const (
	consumerInvite           = "invite"
	consumerListInvitations  = "list_invitations"
	consumerListGrants       = "list_grants"
	consumerResend           = "resend"
	consumerRevokeInvitation = "revoke_invitation"
	consumerApprove          = "approve"
	consumerDeny             = "deny"
	consumerRevokeGrant      = "revoke_grant"
	consumerConfigure        = "configure"
	consumerVersion          = "version"
	consumerCursor           = "cursor"
	consumerContract         = "contract"
	consumerEmailDomainFlag  = "email-domain"
	requirePasskeyFlag       = "require-passkey"
	consumerNewKey           = "new"
)

// TODO(upstream-contract): Keep decision identifiers and the new sentinel in sync with qurl-service.
var consumerDecisionID = regexp.MustCompile(`^[a-f0-9]{64}$`)

const (
	paymentAccessSecondsFlag = "payment-access-seconds"
	stripeAccountFlag        = "stripe-account"
	stripePriceFlag          = "stripe-price"
)

type consumerAccessInput struct {
	allowedEmails                                                                                              []string
	requirePasskey                                                                                             bool
	stripeAccount, stripePrice                                                                                 string
	paymentAccessSeconds                                                                                       int64
	action, decision, email, emailDomain, mode, contract, cursor, kind, credentialID, key, entitlement, expiry string
	version                                                                                                    int64
	expiresAt                                                                                                  *time.Time
	policy                                                                                                     *qurl.ConsumerAccessPolicy
}

func validateConsumerActionFlags(cmd *cobra.Command, action string, allowed map[string][]string) error {
	flags, ok := allowed[action]
	if !ok {
		return exitcode.UsageError(errors.New("unknown access action"))
	}
	for _, name := range []string{requirePasskeyFlag, "email", modeFlag, consumerEmailDomainFlag, ruleFlag, ruleFileFlag, consumerContract, consumerCursor, consumerVersion, "credential-kind", "credential-id", "credential-key", "entitlement", "expires-at", stripeAccountFlag, stripePriceFlag, paymentAccessSecondsFlag, creditPriceFlag} {
		if cmd.Flags().Changed(name) && !slices.Contains(flags, name) {
			return exitcode.UsageError(fmt.Errorf("--%s does not apply to %s", name, action))
		}
	}
	return nil
}

func (o *globalOpts) prepareConsumerAccess(cmd *cobra.Command, input *consumerAccessInput, ruleSelector, ruleFile string) error {
	if cmd.Flags().Changed(requirePasskeyFlag) && !accessrules.EmailAccess(input.mode) {
		return exitcode.UsageError(errors.New("--require-passkey needs an email access mode"))
	}
	if err := validateConsumerDecision(input); err != nil {
		return err
	}
	if err := o.applyConsumerRule(cmd, input, ruleSelector, ruleFile); err != nil {
		return err
	}
	return validateConsumerFields(input)
}

func validateConsumerDecision(input *consumerAccessInput) error {
	needsDecision := slices.Contains([]string{consumerResend, consumerRevokeInvitation, consumerApprove, consumerDeny, consumerRevokeGrant}, input.action)
	if needsDecision != (input.decision != "") {
		return exitcode.UsageError(errors.New("a decision id is required only for decision actions"))
	}
	newKey := input.action == consumerApprove && input.decision == consumerNewKey
	if needsDecision && !consumerDecisionID.MatchString(input.decision) && !newKey {
		return exitcode.UsageError(errors.New("use a decision id from a listing, or new for a key opt-in"))
	}
	if newKey && input.version != 0 {
		return exitcode.UsageError(errors.New("a new key opt-in requires --version 0"))
	}
	minimum := int64(1)
	if newKey || input.action == consumerConfigure {
		minimum = 0
	}
	if (needsDecision || input.action == consumerConfigure) && (input.version < minimum || input.version >= 1<<53-1) {
		return exitcode.UsageError(errors.New("--version must be the current decision or policy version"))
	}
	return nil
}

func validateConsumerFields(input *consumerAccessInput) error {
	if input.requirePasskey && !accessrules.EmailAccess(input.mode) {
		return exitcode.UsageError(errors.New("--require-passkey needs an email access mode"))
	}
	if input.action == consumerInvite && input.email == "" {
		return exitcode.UsageError(errors.New("--email is required"))
	}
	// TODO(upstream-contract): Keep consumer input bounds in sync with qurl-service.
	if len(input.email) > 320 || len(input.cursor) > 4096 || len(input.contract) > 128 || len(input.entitlement) > 256 || len(input.credentialID) > 171 || len(input.key) > 256 {
		return exitcode.UsageError(errors.New("access input is too long"))
	}
	if input.expiry != "" {
		parsed, err := time.Parse(time.RFC3339, input.expiry)
		if err != nil {
			return exitcode.UsageError(errors.New("--expires-at must be an RFC 3339 time"))
		}
		// Exact receipt retries can recover a pending notification after expiry.
		input.expiresAt = &parsed
	}
	if input.action == consumerConfigure && input.policy == nil {
		primary, entries, err := parseEmailPatterns(input.emailDomain)
		if err != nil {
			return exitcode.UsageError(err)
		}
		input.emailDomain, input.allowedEmails = primary, entries
	}
	if input.action == consumerConfigure && input.policy == nil && qurlapi.ValidateConsumerPolicyFields(input.mode, input.contract, input.emailDomain) != nil {
		return exitcode.UsageError(errors.New("choose a valid --mode; --email-domain requires email_domain mode and an exact lowercase DNS domain; --contract requires contract mode"))
	}
	if input.action == consumerApprove {
		return validateConsumerApproval(input)
	}
	return nil
}

func validateConsumerApproval(input *consumerAccessInput) error {
	newKey := input.decision == consumerNewKey
	hasCredential := input.kind != "" || input.credentialID != "" || input.key != ""
	if newKey && (!slices.Contains([]string{"passkey", "device"}, input.kind) || input.credentialID == "" || input.key == "") {
		return exitcode.UsageError(errors.New("a key opt-in requires --credential-kind passkey or device, --credential-id and --credential-key"))
	}
	if !newKey && hasCredential {
		return exitcode.UsageError(errors.New("credential flags apply only to decision-id new"))
	}
	if input.entitlement != "" && (input.expiry == "" || newKey) {
		return exitcode.UsageError(errors.New("contract approval requires --entitlement and --expires-at together, without a key opt-in"))
	}
	// Without a receipt, --expires-at is when a review approval or key opt-in lapses.
	// TODO(upstream-contract): qurl-service accepts expires_at up to 365 days ahead.
	if input.entitlement == "" && input.expiresAt != nil {
		if lead := time.Until(*input.expiresAt); lead <= 0 || lead > 365*24*time.Hour {
			return exitcode.UsageError(errors.New("--expires-at must be in the future and within 365 days"))
		}
	}
	return nil
}

func preserveConsumerPasskeyRequirement(ctx context.Context, client qurlapi.Client, crid string, input *consumerAccessInput, explicit bool) error {
	if explicit || input.action != consumerConfigure || input.version == 0 || input.policy != nil || !accessrules.EmailAccess(input.mode) {
		return nil
	}
	current, err := client.Resource(ctx, crid)
	if err != nil {
		return err
	}
	if current.ConsumerAccess != nil {
		input.requirePasskey = current.ConsumerAccess.RequirePasskey
	}
	return nil
}

func executeConsumerAction(ctx context.Context, owner qurlapi.ConsumerManagementClient, crid string, input *consumerAccessInput) (*qurlapi.ConsumerManagementResult, error) {
	result := &qurlapi.ConsumerManagementResult{Action: input.action, CRID: crid}
	var err error
	switch input.action {
	case consumerInvite:
		result.Invitation, err = owner.InviteConsumer(ctx, crid, input.email)
	case consumerResend:
		result.Invitation, err = owner.ResendConsumerInvitation(ctx, crid, input.decision, input.version)
	case consumerRevokeInvitation:
		result.Invitation, err = owner.RevokeConsumerInvitation(ctx, crid, input.decision, input.version)
	case consumerApprove:
		result.Grant, err = owner.ApproveConsumerGrant(ctx, crid, input.decision, qurl.ConsumerGrantApproval{ExpectedVersion: input.version, CredentialKind: input.kind, CredentialID: input.credentialID, CredentialPublicKey: input.key, EntitlementID: input.entitlement, ExpiresAt: input.expiresAt})
	case consumerDeny:
		result.Grant, err = owner.DenyConsumerGrant(ctx, crid, input.decision, input.version)
	case consumerRevokeGrant:
		result.Grant, err = owner.RevokeConsumerGrant(ctx, crid, input.decision, input.version)
	case consumerConfigure:
		policy := qurl.ConsumerAccessPolicy{RequirePasskey: input.requirePasskey, Mode: input.mode, Version: input.version + 1, ContractID: input.contract, EmailDomain: input.emailDomain, AllowedEmails: input.allowedEmails}
		if input.policy != nil {
			policy = *input.policy
		}
		if err := setStripePayment(&policy, input.stripeAccount, input.stripePrice, input.paymentAccessSeconds); err != nil {
			return nil, err
		}
		err = owner.UpdateConsumerAccess(ctx, crid, input.version, policy)
		// TODO(upstream-contract): The SDK must confirm CRID, policy, and version before success.
		result.Policy = &policy
	case consumerListInvitations:
		var page *qurl.ConsumerPage[qurl.ConsumerInvitation]
		page, err = owner.ListConsumerInvitations(ctx, crid, input.cursor)
		if err == nil {
			result.Invitations = page.Data
			result.NextCursor = page.Meta.NextCursor
		}
	case consumerListGrants:
		var page *qurl.ConsumerPage[qurl.ConsumerGrant]
		page, err = owner.ListConsumerGrants(ctx, crid, input.cursor)
		if err == nil {
			result.Grants = page.Data
			result.NextCursor = page.Meta.NextCursor
		}
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (o *globalOpts) applyConsumerRule(cmd *cobra.Command, input *consumerAccessInput, selector, file string) error {
	if !cmd.Flags().Changed(ruleFlag) && !cmd.Flags().Changed(ruleFileFlag) {
		return nil
	}
	if input.action != consumerConfigure {
		return exitcode.UsageError(errors.New("access rules apply only to configure"))
	}
	definition, err := o.selectedRule(cmd, selector, file)
	if err != nil {
		return err
	}
	if definition.Mode == accessrules.ModePublic {
		return exitcode.UsageError(errors.New("a public rule cannot change an existing resource's privacy"))
	}
	policy := definition.Policy(input.version + 1)
	input.policy = &policy
	return nil
}

var (
	stripeAccountPattern = regexp.MustCompile(`^acct_[A-Za-z0-9]{1,128}$`)
	stripePricePattern   = regexp.MustCompile(`^price_[A-Za-z0-9]{1,128}$`)
)

func setStripePayment(policy *qurl.ConsumerAccessPolicy, account, price string, seconds int64) error {
	if account == "" && price == "" && seconds == 0 {
		return nil
	}
	if policy == nil || policy.Mode != consumerContract || !stripeAccountPattern.MatchString(account) || !stripePricePattern.MatchString(price) || seconds < 0 || seconds > 315360000 {
		return exitcode.UsageError(errors.New("stripe payments require contract access, --stripe-account, --stripe-price and a valid --payment-access-seconds"))
	}
	policy.Payment = &qurl.CRIDPaymentPolicy{AccountID: account, PriceID: price, AccessSeconds: seconds}
	return nil
}
