package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/layervai/qurl-integrations/apps/slack/internal/slacklog"
)

const (
	interactionTypeBlockActions   = "block_actions"
	interactionTypeViewSubmission = "view_submission"
)

// handleInteraction routes Slack interaction POSTs (button clicks,
// modal submissions) to the right inner handler. Unknown interactions
// still ack 200 with an empty body because Slack requires a prompt 200
// even when the bot ignores the event.
//
// The payload arrives form-URL-encoded with a single `payload` field
// carrying the JSON; we decode that nested shape into
// [interactionPayload] so future routes (e.g. the setalias rebind
// confirm modal) can pull state.values out by a known key.
func (h *Handler) handleInteraction(w http.ResponseWriter, body []byte) {
	payload, err := parseInteractionPayload(string(body))
	if err != nil {
		slog.Warn("interaction payload parse failed", "error", err, "body_length", len(body))
		// Slack expects 200 to dismiss the modal even when we can't
		// process it; signaling 4xx here would leave the modal stuck.
		respondJSON(w, http.StatusOK, map[string]any{})
		return
	}
	switch payload.Type {
	case interactionTypeBlockActions:
		logInteractionReceived(payload)
		// Button clicks in messages — currently the per-row "Create qURL"
		// button on `/qurl list`. handleBlockActions acks and dispatches.
		h.handleBlockActions(w, payload)
	case interactionTypeViewSubmission:
		submission := payload.asViewSubmission()
		LogViewSubmission(slog.Default(), &submission)
		switch payload.View.CallbackID {
		case callbackIDConnectorSetup:
			h.handleConnectorSetupSubmission(w, &submission)
		case callbackIDTunnelInstall:
			h.handleTunnelInstallSubmission(w, &submission)
		case callbackIDS3WebsiteInstall:
			h.handleS3WebsiteInstallSubmission(w, &submission)
		case callbackIDTunnelEdit:
			h.handleTunnelEditSubmission(w, &submission)
		case callbackIDExposeURL:
			h.handleExposeURLSubmission(w, &submission)
		case callbackIDExposeURLCreate:
			h.handleExposeURLCreateSubmission(w, &submission)
		case callbackIDFeedback:
			h.handleFeedbackSubmission(w, &submission)
		default:
			// Unknown callback_id — ack 200 (Slack hangs the modal
			// otherwise) and log so a future view drift is visible.
			slog.Info("unknown view_submission callback_id", "callback_id", sanitizeLogValue(payload.View.CallbackID))
			respondJSON(w, http.StatusOK, map[string]any{})
		}
	default:
		logInteractionReceived(payload)
		// Select menus, shortcuts, and any other interaction type we
		// don't wire yet. Ack 200 with an empty body and ignore.
		respondJSON(w, http.StatusOK, map[string]any{})
	}
}

func logInteractionReceived(payload *interactionPayload) {
	slog.Info("interaction received",
		"type", sanitizeLogValue(payload.Type),
		"callback_id", sanitizeLogValue(payload.View.CallbackID),
		"team_id", sanitizeLogValue(payload.Team.ID),
		"user_id", sanitizeLogValue(payload.User.ID),
		"view_id", sanitizeLogValue(payload.View.ID),
	)
}

// handleBlockActions routes Slack block_actions interactions (button clicks in
// posted messages) from `/qurl list` rows: "Create qURL" (mint a one-time qURL,
// same resolve→authorize→mint work as `/qurl get $<slug>`) and the admin-only
// "Edit" (open the tunnel edit modal).
//
// Slack requires a fast 200 ack on the interaction, so the mint runs on the
// bounded async pool and the link is delivered out-of-band via the
// interaction's response_url as a NEW ephemeral message (replace_original
// defaults to false), leaving the list message itself intact. The Edit button
// opens a modal (views.open) inside Slack's trigger window — see
// handleListEditClick.
func (h *Handler) handleBlockActions(w http.ResponseWriter, payload *interactionPayload) {
	if act, ok := findActionByID(payload.Actions, agentFeedbackActionID); ok {
		h.handleAgentFeedbackClick(w, payload, act)
		return
	}
	// Conversation-mode confirm card (distinct action_ids, so order is immaterial
	// — a click yields exactly one matching action_id).
	if act, ok := findActionByID(payload.Actions, agentConfirmApproveActionID); ok {
		h.handleAgentConfirmClick(w, payload, act, true)
		return
	}
	if act, ok := findActionByID(payload.Actions, agentConfirmRejectActionID); ok {
		h.handleAgentConfirmClick(w, payload, act, false)
		return
	}
	// The uninstall confirmation is checked before the resource buttons: its
	// action_id is distinct, and routing it early keeps the destructive path
	// obvious to a reader scanning this dispatch.
	if act, ok := findActionByID(payload.Actions, uninstallConfirmActionID); ok {
		h.handleUninstallConfirmClick(w, payload, act)
		return
	}
	// `/qurl-admin protect` chooser buttons open a guided modal; checked first
	// (distinct action_ids) so a click routes to the opener, not a list mint.
	if _, ok := findActionByID(payload.Actions, exposeConnectorActionID); ok {
		h.handleExposeConnectorClick(w, payload)
		return
	}
	if _, ok := findActionByID(payload.Actions, exposeURLActionID); ok {
		h.handleExposeURLClick(w, payload)
		return
	}
	// Revoke and Edit are checked before Create: a row carries all three
	// buttons, but a single click yields exactly one matching action_id, so
	// matching on action_id routes each button to its own handler.
	if revokeAction, ok := findActionByID(payload.Actions, listRevokeTunnelActionID); ok {
		h.handleListRevokeClick(w, payload, revokeAction)
		return
	}
	// Edit is checked before Create so a row carrying both routes to the modal
	// opener rather than the mint when Edit is the clicked element.
	if editAction, ok := findActionByID(payload.Actions, listEditTunnelActionID); ok {
		h.handleListEditClick(w, payload, editAction)
		return
	}
	// The Enter Portal button on a minted qURL is a Slack URL button: the click
	// opens the qURL directly in the user's browser, so there is NO server work.
	// Slack still POSTs a block_actions interaction, which we ack 200 and drop.
	// Handled explicitly (not via the catch-all below) so a legitimate click — now
	// the primary CTA of every successful get — doesn't fire the "no recognized
	// action" breadcrumb, keeping that log reserved for a button genuinely rendered
	// but never wired. The link-site unlock button of a CRID entry reply is the
	// same kind of URL button.
	_, portal := findActionByID(payload.Actions, enterPortalActionID)
	_, unlock := findActionByID(payload.Actions, linkSiteAccessActionID)
	if portal || unlock {
		respondJSON(w, http.StatusOK, map[string]any{})
		return
	}
	action, ok := findActionByID(payload.Actions, listCreateQurlActionID)
	if !ok {
		// A button we don't handle (or an empty actions array). Ack and
		// ignore so Slack doesn't surface an error to the clicking user.
		// Log the action_ids present so a future button that's rendered
		// into a message but never wired here surfaces as a breadcrumb
		// rather than a silent no-op.
		slog.Info("block_actions: no recognized action", "team_id", sanitizeLogValue(payload.Team.ID), "action_ids", blockActionIDs(payload.Actions))
		respondJSON(w, http.StatusOK, map[string]any{})
		return
	}

	responseURL := payload.ResponseURL
	log := slog.With(
		"command", "list_create_qurl",
		"team_id", sanitizeLogValue(payload.Team.ID),
		"channel_id", sanitizeLogValue(payload.Channel.ID),
		"user_id", sanitizeLogValue(payload.User.ID),
	)

	// The button value is the `$<slug>`/`$<alias>` token (sigil stripped)
	// written when the list rendered. Re-validate it through the SAME
	// grammar `/qurl get` uses so a malformed value fails the same way a
	// typed token would, instead of reaching the resolve/mint path or
	// burning an upstream slug lookup. Our own buttons always carry a
	// valid token, so this is defense-in-depth; the notice is posted
	// out-of-band (h.Go, not the async pool) to keep the ack prompt.
	token, tokErr := parseAliasToken("$" + strings.TrimSpace(action.Value))
	if tokErr != nil {
		log.Warn("list create-qurl: button carried an unparseable token", "error", tokErr)
		h.Go(func() { _ = h.postResponse(log, responseURL, ":warning: "+unexpectedGetShapeMessage) })
		respondJSON(w, http.StatusOK, map[string]any{})
		return
	}

	cmd := &Command{
		Subcommand: SubcmdGet,
		Alias:      token,
		Flags:      map[string]string{},
		Raw:        "get $" + token,
	}
	if !h.startAsyncWorker(log, func(ctx context.Context, log *slog.Logger) {
		h.processButtonGet(ctx, log, responseURL, payload.Team.ID, payload.Enterprise.ID, payload.Channel.ID, payload.User.ID, payload.TriggerID, cmd)
	}) {
		// Pool saturated — don't let the click be a silent no-op. h.Go is
		// wg-tracked but does NOT consume an async slot, so reporting the
		// saturation can't itself deepen it.
		log.Warn("async pool saturated — dropping list Create qURL click")
		h.Go(func() { _ = h.postResponse(log, responseURL, ackBusy) })
	}
	respondJSON(w, http.StatusOK, map[string]any{})
}

// processButtonGet is the async-worker body for the `/qurl list`
// "Create qURL" button. It mints a one-time qURL for the row's resource via
// the same [Handler.getWork] pipeline as `/qurl get $<token>` (delivery guard
// → resolve token + channel-authorize → rate-limit → mint) and posts the
// outcome to the interaction's response_url. The cmd carries no dm/reason
// flags — the button is the plain one-time-use mint.
func (h *Handler) processButtonGet(ctx context.Context, log *slog.Logger, responseURL, teamID, enterpriseID, channelID, userID, triggerID string, cmd *Command) {
	if channelID == "" {
		// Channel-scope guard mirrors processGet: the resolve path is
		// channel-scoped, so a channel-less interaction can't authorize.
		log.Warn("list create-qurl: empty channel_id; refusing channel-less invocation")
		_ = h.postResponse(log, responseURL, ":warning: "+channelRequiredMessage)
		return
	}
	if h.getConversationUnsupported(ctx, log, teamID, enterpriseID, channelID) {
		h.finishGet(log, responseURL, getResult{}, &userError{msg: agentConfirmGetUnsupportedSurfaceReply})
		return
	}
	res, err := h.getWork(ctx, log, &getWorkArgs{
		cmd:          cmd,
		teamID:       teamID,
		enterpriseID: enterpriseID,
		channelID:    channelID,
		userID:       userID,
		triggerID:    triggerID,
	})
	h.finishGet(log, responseURL, res, err)
}

// findActionByID returns the first action in a block_actions payload whose
// action_id matches. Slack sends one entry per clicked element, so a single
// button click yields exactly one match and taking the first is correct for
// that contract. Matching on action_id keeps an unrelated button on a future
// message from triggering the wrong handler.
func findActionByID(actions []interactionAction, actionID string) (interactionAction, bool) {
	for _, a := range actions {
		if a.ActionID == actionID {
			return a, true
		}
	}
	return interactionAction{}, false
}

// blockActionIDs lists the action_ids present in a block_actions payload,
// for the no-recognized-action log breadcrumb.
func blockActionIDs(actions []interactionAction) []string {
	ids := make([]string, 0, len(actions))
	for _, a := range actions {
		ids = append(ids, sanitizeLogValue(a.ActionID))
	}
	return ids
}

func (h *Handler) handleTunnelInstallSubmission(w http.ResponseWriter, payload *ViewSubmission) {
	args, fieldErrors := parseTunnelInstallModalArgs(payload.View.State.Values)
	if len(fieldErrors) > 0 {
		// Field validation keeps Slack's modal open for correction and is not a
		// terminal setup attempt. Wait to audit agent-origin submits until the
		// submitted form has a trusted target and the modal is actually rejected
		// or handed to the install worker.
		respondViewErrors(w, fieldErrors)
		return
	}

	var meta TunnelInstallModalMetadata
	if err := json.Unmarshal([]byte(payload.View.PrivateMetadata), &meta); err != nil {
		// Without parseable modal metadata from the signed Slack request, there is
		// no trusted approver/target pair to attach to an App Home row; keep this
		// as structured logs only.
		slog.Warn("tunnel install modal metadata parse failed", "error", err, "team_id", sanitizeLogValue(payload.Team.ID), "user_id", sanitizeLogValue(payload.User.ID), "view_id", sanitizeLogValue(payload.View.ID))
		respondConnectorInstallModalError(w, "Could not verify this modal. Run /qurl-admin protect-connector again.")
		return
	}
	if meta.TeamID == "" || meta.ChannelID == "" || meta.UserID == "" || meta.ResponseURL == "" {
		// Same as the JSON parse failure: incomplete metadata cannot name a
		// durable approver-scoped audit row without risking misleading output.
		slog.Warn("tunnel install modal metadata incomplete", "team_id", sanitizeLogValue(payload.Team.ID), "user_id", sanitizeLogValue(payload.User.ID), "view_id", sanitizeLogValue(payload.View.ID))
		respondConnectorInstallModalError(w, "Could not verify this modal. Run /qurl-admin protect-connector again.")
		return
	}
	log := slog.With(
		"command", "tunnel_install_modal",
		"team_id", sanitizeLogValue(meta.TeamID),
		"channel_id", sanitizeLogValue(meta.ChannelID),
		"user_id", sanitizeLogValue(meta.UserID),
		"view_id", sanitizeLogValue(payload.View.ID),
	)
	agentAudit, agentActionOK := tunnelInstallAgentAuditFromMetadata(log, &meta, args)
	req := &tunnelInstallRequest{
		teamID:       meta.TeamID,
		enterpriseID: meta.EnterpriseID,
		channelID:    meta.ChannelID,
		userID:       meta.UserID,
		responseURL:  meta.ResponseURL,
		args:         args,
		agentAudit:   agentAudit,
	}
	// The Slack request signature covers the full form body, including the
	// view_submission payload and its private_metadata, so CreatedAtUnix is
	// tamper-resistant once Slack submits the modal. It is still only freshness
	// state minted by our modal JSON; the team/user cross-checks below are the
	// authorization boundary.
	// Expired/future agent-origin modals may audit before those cross-checks;
	// that row intentionally uses the signed metadata opener and target, while
	// any mismatched submitter identity stays in the later warning logs.
	// The timestamp is minted and checked by Slack app pods. Platform clock
	// sync should keep drift tiny; stale modals and far-future timestamps both
	// fail closed instead of minting a fresh enrollment token from stale state.
	modalAge := h.now().Sub(time.Unix(meta.CreatedAtUnix, 0))
	if meta.CreatedAtUnix <= 0 || modalAge > tunnelInstallModalTTL || modalAge < -tunnelBootstrapSkew {
		slog.Warn("tunnel install modal expired", "team_id", sanitizeLogValue(meta.TeamID), "user_id", sanitizeLogValue(meta.UserID), "view_id", sanitizeLogValue(payload.View.ID), "created_at_unix", meta.CreatedAtUnix, "modal_age_ms", modalAge.Milliseconds())
		respondConnectorInstallModalError(w, "This modal expired. Run /qurl-admin protect-connector again.")
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditModalRejectedResult)
		return
	}
	// Slack signs the request envelope, not our private_metadata value by
	// itself. These request-field cross-checks prevent replaying modal state
	// across workspaces or users.
	if payload.Team.ID == "" || payload.Team.ID != meta.TeamID {
		slog.Warn("tunnel install modal team mismatch", "payload_team_id", sanitizeLogValue(payload.Team.ID), "metadata_team_id", sanitizeLogValue(meta.TeamID), "view_id", sanitizeLogValue(payload.View.ID))
		respondConnectorInstallModalError(w, "This modal was opened for a different workspace. Run /qurl-admin protect-connector again.")
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditModalRejectedResult)
		return
	}
	if payload.User.ID == "" || payload.User.ID != meta.UserID {
		slog.Warn("tunnel install modal user mismatch", "payload_user_id", sanitizeLogValue(payload.User.ID), "metadata_user_id", sanitizeLogValue(meta.UserID), "view_id", sanitizeLogValue(payload.View.ID))
		respondConnectorInstallModalError(w, "Only the admin who opened this modal can submit it. Run /qurl-admin protect-connector again to start a new setup.")
		// Keep the App Home row scoped to the legitimate modal opener/approver
		// from signed metadata; the mismatched submitter stays in the warning log.
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditModalRejectedResult)
		return
	}
	if !agentActionOK {
		// Agent metadata was present and signed by Slack, but it was not for this
		// modal action. Treat that as a verified modal rejection, not a slash-like
		// setup attempt, so App Home keeps the approver/target accountability row.
		// The same-workspace/same-user checks above run first so this durable row
		// is still scoped to the verified modal opener.
		respondConnectorInstallModalError(w, "Could not verify this modal. Run /qurl-admin protect-connector again.")
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditActionMismatchResult)
		return
	}
	if h.cfg.AdminStore == nil {
		respondConnectorInstallModalError(w, "Admin features are not configured on this Secure Access Agent deployment.")
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditConfigurationUnavailableResult)
		return
	}
	if h.aliasStore == nil {
		respondConnectorInstallModalError(w, "Channel alias storage is not configured on this Secure Access Agent deployment.")
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditConfigurationUnavailableResult)
		return
	}
	// The valid field state plus signed modal metadata gives agent-origin submits
	// a concrete target before admin/config gates. Slash-origin submits carry no
	// agentAudit and no-op, but agent-origin stale/replay/config rejections now
	// leave the same App Home accountability trace as admin and worker failures.

	// Slack expects modal submissions to be acknowledged quickly; keep this
	// synchronous admin re-check bounded so a slow store fails closed. Use the
	// handler base context, matching slash-command admin gates, so a client
	// abort does not cancel the deliberate fail-closed authorization check.
	adminCtx, cancel := context.WithTimeout(h.baseCtx, adminGateBudget)
	defer cancel()
	authorization, isAdmin, err := h.authorizePolicyWrite(adminCtx, meta.TeamID, meta.UserID)
	if err != nil {
		log.Log(adminCtx, storeErrorLogLevel(adminCtx, err, slog.LevelError), "tunnel install modal admin check failed", "error", err)
		reply := policyAuthorizationReply(err)
		respondConnectorInstallModalError(w, reply)
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditAdminVerificationFailedResult)
		return
	}
	if !isAdmin {
		log.Warn("tunnel install modal denied: non-admin")
		// The same-user gate above means this row belongs to the admin who
		// opened the modal; in practice this is the admin-revoked-mid-flow case.
		respondConnectorInstallModalError(w, "This command is admin-only.")
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditAdminDeniedResult)
		return
	}

	setupStartedAt := time.Unix(meta.CreatedAtUnix, 0)
	req.attemptID = tunnelBootstrapModalAttemptID(payload.View.ID, setupStartedAt)
	if !h.startAsyncWorker(log, func(ctx context.Context, log *slog.Logger) {
		ctx = authorization.Context(ctx)
		result := h.processTunnelInstallCore(ctx, log, req)
		h.recordTunnelInstallAgentAuditAsync(log, req, result)
	}) {
		respondConnectorInstallModalError(w, modalBusyMsg)
		h.recordTunnelInstallAgentAuditAsync(log, req, agentProtectConnectorAuditWorkerUnavailableResult)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{})
}

func parseTunnelInstallModalArgs(values map[string]map[string]interactionStateValue) (args *tunnelInstallArgs, fieldErrors map[string]string) {
	fieldErrors = map[string]string{}

	slug, alias := parseConnectorSlugAndShortcut(values, tunnelInstallBlockSlug, tunnelInstallActionSlug, tunnelInstallBlockShortcut, tunnelInstallActionShortcut, fieldErrors)

	portText, portFound := interactionStateTextOK(values, tunnelInstallBlockLocalPort, tunnelInstallActionLocalPort)
	portRaw := strings.TrimSpace(portText)
	port := defaultTunnelLocalPort
	// Slack marks this input required, so a missing block means client drift or
	// malformed test data. Surface the same field error as an empty value; the
	// operator action is identical.
	if !portFound || portRaw == "" {
		fieldErrors[tunnelInstallBlockLocalPort] = "Use a TCP port from 1 to 65535."
	} else {
		var err error
		port, err = strconv.Atoi(portRaw)
		if err != nil || port < 1 || port > 65535 {
			fieldErrors[tunnelInstallBlockLocalPort] = "Use a TCP port from 1 to 65535."
		}
	}

	envRaw := strings.TrimSpace(interactionStateText(values, tunnelInstallBlockEnvironment, tunnelInstallActionEnvironment))
	env, envMsg := parseTunnelEnvironment(envRaw)
	if envRaw == "" || envMsg != "" {
		fieldErrors[tunnelInstallBlockEnvironment] = "Choose one of the listed target environments."
	}

	webRef := strings.TrimSpace(interactionStateText(values, tunnelInstallBlockWebRef, tunnelInstallActionWebRef))
	if envRaw != "" && envMsg == "" {
		// Web-ref grammar depends on the selected environment. If Slack ever
		// sends an invalid environment value, show that primary field error
		// first instead of guessing which web-ref grammar to apply.
		if msg := tunnelWebRefValidationMessage(env, webRef); msg != "" {
			fieldErrors[tunnelInstallBlockWebRef] = msg
		}
	}

	if len(fieldErrors) > 0 {
		return nil, fieldErrors
	}
	args = &tunnelInstallArgs{
		Slug:        slug,
		Alias:       alias,
		LocalPort:   port,
		Environment: env,
		WebRef:      webRef,
	}
	// Re-check at the shared construction boundary so a future edit cannot
	// carry stale or cross-field-invalid values after relaxing the earlier
	// field-error path.
	if msg := validateTunnelInstallArgs(args); msg != "" {
		fieldErrors[tunnelInstallBlockWebRef] = msg
		return nil, fieldErrors
	}
	return args, nil
}

func parseConnectorSlugAndShortcut(values map[string]map[string]interactionStateValue, slugBlockID, slugActionID, shortcutBlockID, shortcutActionID string, fieldErrors map[string]string) (slug, alias string) {
	slug = strings.TrimPrefix(strings.TrimSpace(interactionStateText(values, slugBlockID, slugActionID)), "$")
	if !tunnelSlugPattern.MatchString(slug) {
		fieldErrors[slugBlockID] = "Use 3-64 lowercase letters, numbers, and hyphens. Start with a letter and end with a letter or number."
	}

	shortcutRaw := strings.TrimSpace(interactionStateText(values, shortcutBlockID, shortcutActionID))
	alias = slug
	if shortcutRaw != "" && !strings.HasPrefix(shortcutRaw, "$") {
		shortcutRaw = "$" + shortcutRaw
	}
	if shortcutRaw != "" {
		var aliasReason string
		alias, aliasReason = validateChannelShortcutToken(shortcutRaw)
		if aliasReason != "" {
			fieldErrors[shortcutBlockID] = aliasReason
		}
	}
	return slug, alias
}

func interactionStateText(values map[string]map[string]interactionStateValue, blockID, actionID string) string {
	text, _ := interactionStateTextOK(values, blockID, actionID)
	return text
}

func interactionStateTextOK(values map[string]map[string]interactionStateValue, blockID, actionID string) (string, bool) {
	block, ok := values[blockID]
	if !ok {
		return "", false
	}
	value, ok := block[actionID]
	if !ok {
		return "", false
	}
	return value.text(), true
}

// interactionStateConversations reads a multi_conversations_select's
// selected_conversations from the submitted view state. Returns nil when the
// block/action is absent — an optional channel multi-select left empty submits
// with no entry, which the Edit modal treats as "no channels selected".
func interactionStateConversations(values map[string]map[string]interactionStateValue, blockID, actionID string) []string {
	block, ok := values[blockID]
	if !ok {
		return nil
	}
	return block[actionID].SelectedConversations
}

func respondViewErrors(w http.ResponseWriter, fieldErrors map[string]string) {
	respondJSON(w, http.StatusOK, map[string]any{
		respFieldResponseAction: "errors",
		"errors":                fieldErrors,
	})
}

func respondConnectorInstallModalError(w http.ResponseWriter, message string) {
	view, err := ConnectorInstallErrorModal(message)
	if err != nil {
		slog.Error("connector install modal error render failed", "error", err)
		// Last-ditch fallback: Slack may silently drop this field-level error if
		// the current view no longer contains the slug block, but it still gives
		// the original install modal a user-visible failure path.
		respondViewErrors(w, map[string]string{tunnelInstallBlockSlug: "qURL Connector setup failed. Contact support."})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		respFieldResponseAction: respActionUpdate,
		respFieldView:           json.RawMessage(view),
	})
}

// tunnelWebRefKindForEnvironment is the shared typed/modal compatibility policy.
func tunnelWebRefKindForEnvironment(env tunnelInstallEnvironment) (tunnelInstallWebRefKind, bool) {
	switch env {
	case tunnelEnvDocker:
		return tunnelWebRefKindContainer, true
	case tunnelEnvCompose:
		return tunnelWebRefKindService, true
	case tunnelEnvECSFargate, tunnelEnvKubernetes:
		return tunnelWebRefKindNone, true
	default:
		return tunnelWebRefKindNone, false
	}
}

func tunnelWebRefValidationMessage(env tunnelInstallEnvironment, value string) string {
	if value == "" {
		return ""
	}
	kind, known := tunnelWebRefKindForEnvironment(env)
	if !known {
		return "Choose a target environment before setting a Docker service or container."
	}
	switch kind {
	case tunnelWebRefKindService:
		if dockerComposeServicePattern.MatchString(value) {
			return ""
		}
		return "Use a Docker Compose service name with letters, numbers, underscores, or hyphens. Dots are not allowed."
	case tunnelWebRefKindContainer:
		if dockerContainerRefPattern.MatchString(value) {
			return ""
		}
		return "Use a Docker container name or ID with letters, numbers, dots, underscores, or hyphens."
	case tunnelWebRefKindNone:
		return "Leave blank for ECS/Fargate and Kubernetes; those installs run the sidecar inside the same task or pod."
	default:
		return "Choose a target environment before setting a Docker service or container."
	}
}

// tunnelWebRefKindValidationMessage protects the typed-command grammar. The
// guided modal has a single optional web-ref field, so it validates via
// tunnelWebRefValidationMessage after reading the selected environment.
func tunnelWebRefKindValidationMessage(env tunnelInstallEnvironment, kind tunnelInstallWebRefKind) string {
	if kind == tunnelWebRefKindNone {
		return ""
	}
	expected, known := tunnelWebRefKindForEnvironment(env)
	if known && kind == expected {
		return ""
	}
	if expected == tunnelWebRefKindService {
		return "Use `service:<service-name>` with Docker Compose installs."
	}
	if kind == tunnelWebRefKindService {
		return "Use `service:<service-name>` only with `env:docker-compose`; use `container:<container-name>` or `web_container:<container-name>` for Docker container installs."
	}
	if kind == tunnelWebRefKindContainer {
		return "Use `container:<container-name>` or `web_container:<container-name>` only with Docker container installs."
	}
	return ""
}

func validateTunnelInstallArgs(args *tunnelInstallArgs) string {
	if args == nil {
		return "qURL Connector setup is missing install arguments."
	}
	if msg := tunnelWebRefValidationMessage(args.Environment, args.WebRef); msg != "" {
		return msg
	}
	return tunnelWebRefKindValidationMessage(args.Environment, args.WebRefKind)
}

// ViewSubmission is the subset of Slack's view_submission payload we read.
// Fields we don't touch are intentionally elided so the JSON unmarshal is
// forgiving to upstream additions.
type ViewSubmission struct {
	Type string          `json:"type"`
	Team interactionID   `json:"team"`
	User interactionID   `json:"user"`
	View interactionView `json:"view"`
}

type interactionID struct {
	ID string `json:"id"`
}

type interactionView struct {
	ID              string `json:"id"`
	CallbackID      string `json:"callback_id"`
	PrivateMetadata string `json:"private_metadata"`
	State           struct {
		Values map[string]map[string]interactionStateValue `json:"values"`
	} `json:"state"`
}

// interactionPayload is the union of Slack interaction payload fields we read.
// View submissions are projected into [ViewSubmission] before dispatch, while
// block actions keep using this wider interaction shape.
type interactionPayload struct {
	Type       string          `json:"type"`
	Team       interactionID   `json:"team"`
	Enterprise interactionID   `json:"enterprise"`
	User       interactionID   `json:"user"`
	View       interactionView `json:"view"`
	TriggerID  string          `json:"trigger_id"`
	// Channel, ResponseURL, and Actions are populated on block_actions
	// (button click) payloads. Channel is the conversation the button was
	// clicked in (the mint authorizes against it); ResponseURL is where
	// the minted link is delivered; Actions carries the clicked element(s).
	Channel     interactionID       `json:"channel"`
	ResponseURL string              `json:"response_url"`
	Actions     []interactionAction `json:"actions"`
}

func (p *interactionPayload) asViewSubmission() ViewSubmission {
	if p == nil {
		return ViewSubmission{}
	}
	// Read-only projection: View.State.Values intentionally shares the parsed
	// map with the interaction envelope.
	return ViewSubmission{
		Type: p.Type,
		Team: p.Team,
		User: p.User,
		View: p.View,
	}
}

// interactionAction is one entry of a block_actions payload's `actions`
// array (the elements the user interacted with). For our list button,
// Value carries the `$<slug>`/`$<alias>` token (sigil stripped).
type interactionAction struct {
	ActionID string `json:"action_id"`
	Value    string `json:"value"`
}

type interactionStateValue struct {
	Value          string                     `json:"value"`
	SelectedOption *interactionSelectedOption `json:"selected_option"`
	// SelectedConversations carries a multi_conversations_select's chosen
	// conversation IDs (the /qurl list Edit modal's "expose to channels"
	// field). Absent for plain inputs and static selects.
	SelectedConversations []string `json:"selected_conversations"`
}

func (v interactionStateValue) text() string {
	// Slack block elements populate either value (plain inputs) or
	// selected_option (static_select). If a malformed payload sends both,
	// prefer the direct value because it is the text-input contract.
	if v.Value != "" {
		return v.Value
	}
	if v.SelectedOption != nil {
		return v.SelectedOption.Value
	}
	return ""
}

// S3 bucket, prefix, and index fields are intentionally absent: they can reveal
// customer infrastructure/object layout and remain redacted. Region is coarse,
// low-sensitivity deployment context and is safe for operational diagnostics.
var interactionStateLogAllowlist = map[string]map[string]struct{}{
	connectorSetupBlockType: {
		connectorSetupActionType: {},
	},
	tunnelInstallBlockSlug: {
		tunnelInstallActionSlug: {},
	},
	tunnelInstallBlockShortcut: {
		tunnelInstallActionShortcut: {},
	},
	tunnelInstallBlockEnvironment: {
		tunnelInstallActionEnvironment: {},
	},
	tunnelInstallBlockLocalPort: {
		tunnelInstallActionLocalPort: {},
	},
	tunnelInstallBlockWebRef: {
		tunnelInstallActionWebRef: {},
	},
	s3WebsiteInstallBlockSlug: {
		s3WebsiteInstallActionSlug: {},
	},
	s3WebsiteInstallBlockShortcut: {
		s3WebsiteInstallActionShortcut: {},
	},
	s3WebsiteInstallBlockEnvironment: {
		s3WebsiteInstallActionEnvironment: {},
	},
	s3WebsiteInstallBlockRegion: {
		s3WebsiteInstallActionRegion: {},
	},
}

// viewSubmissionStateLogAllowlist contains submitted values that are useful
// diagnostics and safe to emit. It inherits the tunnel-install fields already
// considered safe for interaction logging: operator-entered resource aliases,
// ports, and target-environment hints rather than credentials. Feedback keeps
// only the category select because summary/details are free-form user text.
var viewSubmissionStateLogAllowlist = func() map[string]map[string]struct{} {
	allowlist := cloneStateLogAllowlist(interactionStateLogAllowlist)
	allowlist[feedbackBlockType] = map[string]struct{}{
		feedbackActionType: {},
	}
	return allowlist
}()

// viewSubmissionBlockIDs is the package-owned classification registry for
// submitted view state blocks. Add new modal blocks here when they are rendered,
// then classify them through viewSubmissionStateLogAllowlist or
// redactedSubmissionBlockIDs. claimCodeBlockID is included even though no
// current modal renders it because issue #432 tracks it as a must-redact
// compatibility contract. This registry is a review/test reminder rather than
// the runtime safety boundary; unregistered future blocks still redact by
// default in sanitizedViewSubmissionStateValues.
var viewSubmissionBlockIDs = []string{
	claimCodeBlockID,
	connectorSetupBlockType,
	tunnelInstallBlockSlug,
	tunnelInstallBlockShortcut,
	tunnelInstallBlockEnvironment,
	tunnelInstallBlockLocalPort,
	tunnelInstallBlockWebRef,
	s3WebsiteInstallBlockSlug,
	s3WebsiteInstallBlockShortcut,
	s3WebsiteInstallBlockEnvironment,
	s3WebsiteInstallBlockBucket,
	s3WebsiteInstallBlockRegion,
	s3WebsiteInstallBlockPrefix,
	s3WebsiteInstallBlockIndex,
	tunnelEditBlockDisplayName,
	tunnelEditBlockAliases,
	tunnelEditBlockChannels,
	exposeURLBlockResource,
	exposeURLBlockAlias,
	exposeURLBlockTarget,
	feedbackBlockType,
	feedbackBlockSummary,
	feedbackBlockDetails,
}

func cloneStateLogAllowlist(in map[string]map[string]struct{}) map[string]map[string]struct{} {
	out := make(map[string]map[string]struct{}, len(in))
	for blockID, actions := range in {
		actionCopy := make(map[string]struct{}, len(actions))
		for actionID := range actions {
			actionCopy[actionID] = struct{}{}
		}
		out[blockID] = actionCopy
	}
	return out
}

func interactionStateLogValues(values map[string]map[string]interactionStateValue) map[string]map[string]any {
	// Block-action diagnostics keep the historical allowlist-and-drop shape.
	// View submissions carry richer user state and use
	// sanitizedViewSubmissionStateValues, which emits sentinels for redacted or
	// unclassified blocks instead.
	logValues := make(map[string]map[string]any, len(values))
	for blockID, actions := range values {
		allowedActions, ok := interactionStateLogAllowlist[blockID]
		if !ok {
			continue
		}
		inner := make(map[string]any, len(actions))
		for actionID, v := range actions {
			if _, ok := allowedActions[actionID]; !ok {
				continue
			}
			inner[actionID] = v.logValue()
		}
		if len(inner) > 0 {
			logValues[blockID] = inner
		}
	}
	return logValues
}

type interactionSelectedOption struct {
	Value string `json:"value"`
}

func (v interactionStateValue) logValue() any {
	if text := v.text(); text != "" {
		return slacklog.Value(text)
	}
	if len(v.SelectedConversations) > 0 {
		return slacklog.Values(v.SelectedConversations)
	}
	return ""
}

// LogValue implements [slog.LogValuer] so a `slog` call that takes
// the payload as a value (`slog.Info("interaction", "payload", p)`)
// emits a stable group shape. State values are emitted only for known
// non-secret tunnel-install blocks; future secret-bearing blocks are redacted
// by default unless explicitly added to interactionStateLogAllowlist.
//
// The pointer receiver is intentional for this private wide envelope: it keeps
// nil *interactionPayload logs safe. Use ViewSubmission for the value-safe
// view-submission logging shape.
func (p *interactionPayload) LogValue() slog.Value {
	if p == nil {
		return slog.AnyValue(nil)
	}
	return slog.GroupValue(
		slog.String("type", slacklog.Value(p.Type)),
		slog.String("team_id", slacklog.Value(p.Team.ID)),
		slog.String("user_id", slacklog.Value(p.User.ID)),
		slog.String("trigger_id", slacklog.Value(p.TriggerID)),
		slog.String("view_id", slacklog.Value(p.View.ID)),
		slog.String("callback_id", slacklog.Value(p.View.CallbackID)),
		slog.Any("state_values", interactionStateLogValues(p.View.State.Values)),
	)
}

// LogViewSubmission emits the supported view-submission diagnostic shape.
// Submitted state is sanitized through [IsRedactedSubmissionBlock] before it
// reaches slog so a future diagnostic call site does not need to remember the
// redaction contract. It keeps the generic "interaction received" message used
// by other interaction logs; view submissions intentionally add sanitized
// state_values for richer modal diagnostics.
func LogViewSubmission(log *slog.Logger, payload *ViewSubmission) {
	if log == nil {
		log = slog.Default()
	}
	if payload == nil {
		return
	}
	log.Info("interaction received", viewSubmissionLogArgs(payload)...)
}

// LogValue implements [slog.LogValuer] for the narrower view-submission type,
// so direct `slog.Any("submission", payload)` calls use the same redacted
// representation as [LogViewSubmission] for both pointer and value payloads.
//
//nolint:gocritic // Value receiver keeps non-pointer slog.Any calls from reflect-logging raw State.Values.
func (p ViewSubmission) LogValue() slog.Value {
	return slog.GroupValue(viewSubmissionLogAttrs(&p)...)
}

func viewSubmissionLogAttrs(p *ViewSubmission) []slog.Attr {
	return []slog.Attr{
		slog.String("type", slacklog.Value(p.Type)),
		slog.String("team_id", slacklog.Value(p.Team.ID)),
		slog.String("user_id", slacklog.Value(p.User.ID)),
		slog.String("view_id", slacklog.Value(p.View.ID)),
		slog.String("callback_id", slacklog.Value(p.View.CallbackID)),
		slog.Any("state_values", sanitizedViewSubmissionStateValues(p.View.State.Values)),
	}
}

func viewSubmissionLogArgs(p *ViewSubmission) []any {
	attrs := viewSubmissionLogAttrs(p)
	args := make([]any, len(attrs))
	for i, attr := range attrs {
		args[i] = attr
	}
	return args
}

// sanitizedViewSubmissionStateValues is safe by default: only explicitly
// allowlisted block/action pairs emit values. Registered sensitive blocks and
// unknown future blocks are represented by a whole-block sentinel so a new modal
// cannot silently leak submitted state before its fields are classified.
func sanitizedViewSubmissionStateValues(values map[string]map[string]interactionStateValue) map[string]any {
	logValues := make(map[string]any, len(values))
	for blockID, actions := range values {
		if IsRedactedSubmissionBlock(blockID) {
			logValues[slacklog.Value(blockID)] = redactedSubmissionBlockValue(slacklog.Value(blockID))
			continue
		}
		allowedActions, ok := viewSubmissionStateLogAllowlist[blockID]
		if !ok {
			logValues[slacklog.Value(blockID)] = redactedSubmissionBlockValue(slacklog.Value(blockID))
			continue
		}
		inner := make(map[string]any, len(actions))
		for actionID, value := range actions {
			if _, ok := allowedActions[actionID]; !ok {
				continue
			}
			// Preserve empty allowlisted fields: validation diagnostics can need
			// to distinguish present-but-blank input from a missing block/action.
			inner[actionID] = value.logValue()
		}
		if len(inner) > 0 {
			logValues[blockID] = inner
			continue
		}
		// If an allowlisted block only carried unexpected sibling actions, drop
		// it instead of emitting a sentinel. The block is known non-secret, and
		// the unexpected values should stay invisible rather than become log
		// noise.
	}
	return logValues
}

func redactedSubmissionBlockValue(blockID string) string {
	return fmt.Sprintf("<redacted: %s>", blockID)
}

// parseInteractionPayload decodes the `payload=` form field Slack
// sends on every interaction POST. Returns nil + error if the
// payload field is missing or malformed.
func parseInteractionPayload(formBody string) (*interactionPayload, error) {
	v, err := url.ParseQuery(formBody)
	if err != nil {
		return nil, fmt.Errorf("parse form: %w", err)
	}
	raw := v.Get("payload")
	if raw == "" {
		return nil, errors.New("missing payload field")
	}
	var p interactionPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("unmarshal payload: %w", err)
	}
	return &p, nil
}
