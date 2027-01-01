package internal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/layervai/qurl-integrations/apps/slack/internal/slacklog"
	"github.com/layervai/qurl-integrations/shared/client"
)

// revokeUsageMessage is the arg hint for `/qurl-admin revoke`. A static prod
// literal like [getUsageMessage] — these inline usage hints don't run the
// non-prod command-name rewrite that the help messages do.
const revokeUsageMessage = "Usage: `/qurl-admin revoke $<id>` — revoke a protected resource (and all its qURLs) by the id shown in `/qurl list`."

// commonRevokeFailedMessage is the catch-all when a non-userError leaks from
// the resolve step. Defensive — [Handler.resolveTokenForGet] always returns a
// *userError — but a future refactor mustn't leak an internal error to Slack.
const commonRevokeFailedMessage = "Failed to revoke the resource. Please try again."

// revokeLifecycleUncertainNote qualifies a confirmed revoke with incomplete inspection.
const revokeLifecycleUncertainNote = ":warning: Lifecycle checks were incomplete. Follow the workload teardown steps above."

// Two advisory calls must leave most of the async worker budget for DELETE.
const revokeAdvisoryTimeout = 3 * time.Second

// revokeTeardownNote is appended only to successful revoke replies. It LEADS
// with what revoke did do — qurl-service flips the resource to revoked (new
// viewers blocked) and deletes its viewer sessions — because to an admin of a
// security product an opener like "revoking doesn't stop X" reads as "the
// revoke didn't work", and that's a support ticket. The gap and the teardown
// steps follow. Connector before S3 origin matches the Docker dependency (the
// connector runs `--network container:<origin>`).
//
// Nothing falsifiable is named — no command, container name, or console path.
// The install environment isn't persisted, and displayToken may be a channel
// alias while containers are named off the connector slug, so naming one would
// be actively wrong. "Workloads you run", not "customer-hosted": the reader IS
// the customer.
// TODO(upstream-contract): Revisit when layervai/qurl-service#1411 makes revoke
// terminate active tunnel sessions; customer-hosted workloads remain operator-owned.
const revokeTeardownNote = "New viewers are blocked and existing viewer sessions deleted. Workloads you run keep running: if you installed a qURL Connector for this resource, stop and remove it, then the S3 origin workload for an S3 static site."

// revokeConfirmText is the confirm-dialog body shared by the `/qurl list`
// Revoke button and the `/qurl-admin revoke` prompt. It spells out the blast
// radius: revoke destroys the resource (and every qURL on it) in EVERY channel
// it's protected in — not an un-expose of the current channel (that's what the
// Edit modal's channel multi-select does). Edit and Revoke sit side by side, so
// the copy makes the difference explicit.
//
// NO bold here: Slack's confirm dialog doesn't render `*bold*`, even though
// withConfirmDialog types this text as mrkdwn — a bold span just shows its raw
// asterisks, which is what made the popup look unformatted. Newlines ARE honored
// (an mrkdwn paragraph break), so the irreversibility warning sits on its own
// line for weight.
const revokeConfirmText = "This revokes the resource and every qURL on it, in every channel it's protected in.\n\nIt can't be undone."

// handleRevoke implements `/qurl-admin revoke $<id|alias>`. Rather than
// revoking immediately, it resolves + channel-authorizes the token and posts
// the SAME red Revoke button the `/qurl list` row carries (with its native
// confirm dialog); the delete happens only when the admin clicks + confirms
// (handleListRevokeClick). So the typed and button surfaces share one
// confirmation and one delete path — a destructive verb shouldn't fire on a
// bare keystroke. Resolving is multi-hop (channel alias → slug fallback), so it
// acks via [Handler.runAsync] and posts the prompt to response_url, like
// `/qurl get`.
//
// The admin gate runs SYNC before the ack so a non-admin gets an immediate
// "admin-only" reply (and never sees a Revoke button) rather than "Working on
// it…" followed by a denial. requireAdminSync writes the denial and returns
// false; on success it writes nothing, leaving runAsync to own the ack — so
// `w` is written exactly once on either path.
func (h *Handler) handleRevoke(requestCtx context.Context, w http.ResponseWriter, values url.Values) {
	text := strings.TrimSpace(values.Get(fieldText))
	cmd, err := Parse(text)
	if err != nil {
		// Bare `revoke` (ErrEmptyResource) or a sigil-less token
		// (ErrMissingSigil) → the usage hint so the user learns the grammar;
		// other shape errors (invalid alias, surplus arg) surface verbatim.
		// Mirrors handleGet's ErrEmptyResource handling.
		if errors.Is(err, ErrEmptyResource) || errors.Is(err, ErrMissingSigil) {
			respondSlack(w, ":warning: "+revokeUsageMessage)
			return
		}
		respondSlack(w, ":warning: "+err.Error())
		return
	}
	if cmd.Subcommand != SubcmdRevoke || cmd.Alias == "" {
		// Defensive: the dispatcher routed `revoke` here but the parser
		// disagreed (or a future parser change left Alias empty). Surface the
		// usage hint rather than dispatching an unresolvable revoke.
		respondSlack(w, ":warning: "+revokeUsageMessage)
		return
	}
	teamID := strings.TrimSpace(values.Get(fieldTeamID))
	userID := strings.TrimSpace(values.Get(fieldUserID))
	// Gate AdminStore-nil FIRST, matching handleAdmin. requireAdminSync
	// dereferences AdminStore (CheckAdmin) with no nil check, and on a
	// no-DDB deploy (buildAdminStore returns nil when the QURL_*_TABLE env
	// vars are unset) that's a nil-deref — and it fires SYNC, before the
	// runAsync hop, so startAsyncWorker's recover doesn't cover it. Routing
	// `revoke` straight here (rather than through handleAdmin) bypassed the
	// store guard the membership verbs get, so re-add it: a no-DDB deploy
	// gets the same friendly "not configured" reply on revoke as on
	// add/remove/admins instead of a panic + broken response.
	if !h.requireAdminStoreSync(w) {
		return
	}
	if !h.requireAdminSync(requestCtx, w, teamID, userID, AdminActionRevoke) {
		return
	}
	h.runAsync(w, "revoke", values, func(ctx context.Context, log *slog.Logger) {
		h.processRevoke(ctx, log, values, cmd)
	})
}

// processRevoke is the async-worker body for `/qurl-admin revoke`: it resolves
// the `$<id|alias>` to a resource_id (channel-scoped authorization, the same
// resolver `/qurl get` uses) and then — instead of deleting — posts the SAME
// red Revoke button + confirm dialog the `/qurl list` row carries. The delete
// runs only on click + confirm (handleListRevokeClick), so both surfaces share
// one confirmation and one delete path. Resolving up front means a typo'd or
// unauthorized `$<id>` fails fast here, before any confirm prompt is shown.
func (h *Handler) processRevoke(ctx context.Context, log *slog.Logger, values url.Values, cmd *Command) {
	responseURL := values.Get(fieldResponseURL)
	teamID := values.Get(fieldTeamID)
	channelID := values.Get(fieldChannelID)
	userID := values.Get(fieldUserID)

	if channelID == "" {
		// resolveTokenForGet is channel-scoped, so a channel-less invocation
		// can't authorize. Mirrors processGet's guard.
		log.Warn("revoke: empty channel_id; refusing channel-less invocation")
		_ = h.postResponse(log, responseURL, ":warning: "+channelRequiredMessage)
		return
	}

	resourceID, err := h.resolveTokenForGet(ctx, log, teamID, channelID, userID, cmd.Alias)
	if err != nil {
		var ue *userError
		if errors.As(err, &ue) {
			_ = h.postResponse(log, responseURL, ":warning: "+ue.msg)
			return
		}
		log.Error("revoke: unexpected non-userError from resolveTokenForGet", "error", err)
		_ = h.postResponse(log, responseURL, ":warning: "+commonRevokeFailedMessage)
		return
	}

	// Post the confirm button (the same danger button + native confirm dialog
	// the /qurl list row renders) rather than deleting now. The click →
	// handleListRevokeClick re-gates admin and performs the delete, so the
	// typed and button surfaces converge on one confirmation + one delete path.
	revokeVal, ok := buildTunnelRevokeButtonValue(resourceID, cmd.Alias)
	if !ok {
		// Unreachable: the value is two short fields, well under the cap. Bail
		// loudly rather than posting a button that can't carry the resource_id.
		log.Error("revoke: revoke-button value exceeded Slack's cap", "team_id", sanitizeLogValue(teamID), "resource_id", resourceID)
		_ = h.postResponse(log, responseURL, ":warning: "+commonRevokeFailedMessage)
		return
	}
	blocks := []any{
		sectionBlock(fmt.Sprintf("Revoke `$%s`?", escapeMrkdwnCode(cmd.Alias))),
		actionsBlock(withConfirmDialog(
			dangerButtonElement(listRevokeButtonLabel, listRevokeTunnelActionID, revokeVal),
			"Revoke $"+escapeMrkdwnCode(cmd.Alias)+"?",
			revokeConfirmText,
			"Revoke",
		)),
	}
	_ = h.postResponseBlocks(log, responseURL, fmt.Sprintf("Confirm revoke of `$%s`", escapeMrkdwnCode(cmd.Alias)), blocks)
}

// revokeResource calls DELETE /v1/resources/{resourceID} and returns the
// user-facing reply. displayToken is the sigil-stripped `$<slug>` the caller
// referenced (for the reply copy); resourceID is the resolved `r_…` id. Shared
// by the `/qurl-admin revoke` slash path and the `/qurl list` Revoke button so
// both render identical replies + error mapping. Does NOT gate admin — callers
// gate first (requireAdminSync on the slash path; a CheckAdmin re-check on the
// button click).
func (h *Handler) revokeResource(ctx context.Context, log *slog.Logger, teamID, userID, resourceID, displayToken string) string {
	return h.revokeResourceResult(ctx, log, teamID, userID, resourceID, displayToken).cardText
}

// Callers supply escaped workspace/user log fields; this core adds the resource.
func (h *Handler) revokeResourceResult(ctx context.Context, log *slog.Logger, teamID, userID, resourceID, displayToken string) actionCoreResult {
	log = log.With("resource_id", sanitizeLogValue(resourceID))
	c, err := h.authenticatedClient(ctx, teamID)
	if err != nil {
		log.Log(ctx, storeErrorLogLevel(ctx, err, slog.LevelError), "revoke: failed to get API key", "error", sanitizeLogValue(err.Error()))
		return newActionCoreResult(false, authErrorMessage(err, commandUser), "Workspace API key was not available.")
	}
	readCtx, cancelRead := context.WithTimeout(ctx, revokeAdvisoryTimeout)
	resource, err := c.GetResource(readCtx, resourceID)
	cancelRead()
	resourceType := ""
	if resource != nil {
		resourceType = resource.Type
	}
	degradedReason := ""
	if err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case http.StatusNotFound, http.StatusGone:
				log.Info("revoke: resource not found before lifecycle teardown")
				cleanupNote := h.purgeResourceBindings(ctx, log, teamID, resourceID)
				return newActionCoreResult(false, fmt.Sprintf("`$%s` not found — already revoked, or check the id.", escapeMrkdwnCode(displayToken))+cleanupNote, "Resource was not found or was already revoked.")
			case http.StatusUnauthorized, http.StatusForbidden:
				log.Warn("revoke: upstream auth rejected", "status", apiErr.StatusCode)
				return newActionCoreResult(false, "This workspace's API key was rejected by the qURL service — re-run `/qurl setup <email>` to reconnect.", "Workspace API key was rejected.")
			}
		}
		degradedReason = "read_failed"
		log.Error("read resource before revoke failed; proceeding to delete", "error", sanitizeLogValue(err.Error()))
	} else {
		switch resourceType {
		case client.ResourceTypeURL, client.ResourceTypeTunnel:
			// Known types use the normal lifecycle path below.
		default:
			degradedReason = "unknown_type"
			log.Error("revoke: unknown resource type; proceeding to delete", "type", sanitizeLogValue(resourceType))
		}
	}
	// Prefer revoking viewer access to leaving it granted when inspection fails,
	// even if a real tunnel's sharing stop also fails. Connector plumbing can remain;
	// revokeTeardownNote explains manual teardown. Recognized tunnels still stop
	// first to quiesce their serving state before DELETE.
	// TODO(upstream-contract): qurl-service rejects non-tunnel sharing writes; DELETE authorizes independently.
	var sharingErr error
	switch {
	case degradedReason != "":
		sharingCtx, cancelSharing := context.WithTimeout(ctx, revokeAdvisoryTimeout)
		_, sharingErr = c.SetSharing(sharingCtx, resourceID, "off")
		cancelSharing()
	case resourceType == client.ResourceTypeTunnel:
		_, sharingErr = c.SetSharing(ctx, resourceID, "off")
	}
	if sharingErr != nil {
		var apiErr *client.APIError
		if !errors.As(sharingErr, &apiErr) || (apiErr.StatusCode != http.StatusNotFound && apiErr.StatusCode != http.StatusGone) {
			if degradedReason == "" {
				log.Error("stop tunnel sharing before revoke failed", "error", sanitizeLogValue(sharingErr.Error()))
				return newActionCoreResult(false, ":warning: "+sanitizeAPIError(sharingErr, fmt.Sprintf("Failed to stop sharing `$%s` before revoke", escapeMrkdwnCode(displayToken))), "Sharing could not be stopped before revoke.")
			}
			log.Warn("optional sharing stop failed; proceeding to revoke", "error", sanitizeLogValue(sharingErr.Error()), "degraded_reason", degradedReason)
		}
		// A 404/410 may be a concurrent delete. With degraded metadata, other
		// stop failures are advisory too; DELETE still authorizes the revoke.
	}
	if err := c.DeleteResource(ctx, resourceID); err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case http.StatusNotFound, http.StatusGone:
				// Already revoked, or a stale/typo'd id. displayToken is
				// alias-charset (parseAliasToken / a list-rendered slug), but
				// route it through escapeMrkdwnCode anyway — cheap insurance
				// against a code-span break-out if the charset ever widens.
				log.Info("revoke: resource not found (already revoked or typo'd)")
				// Confirmed gone upstream — the out-of-band-delete case where an
				// orphaned `$alias` is MOST likely (some other surface deleted the
				// resource without sweeping the bot's channel policies). Sweep here
				// too, not only on the live-delete path. Idempotent and safe: for a
				// genuinely typo'd id that references no channel, it's a no-op.
				cleanupNote := h.purgeResourceBindings(ctx, log, teamID, resourceID)
				return newActionCoreResult(false, fmt.Sprintf("`$%s` not found — already revoked, or check the id.", escapeMrkdwnCode(displayToken))+cleanupNote, "Resource was not found or was already revoked.")
			case http.StatusUnauthorized, http.StatusForbidden:
				// API key rejected — point at /qurl setup so the admin has
				// a concrete reconnect path rather than a generic error.
				log.Warn("revoke: upstream auth rejected", "status", apiErr.StatusCode)
				return newActionCoreResult(false, "This workspace's API key was rejected by the qURL service — re-run `/qurl setup <email>` to reconnect.", "Workspace API key was rejected.")
			}
		}
		log.Error("revoke resource failed", "error", sanitizeLogValue(err.Error()))
		return newActionCoreResult(false, ":warning: "+sanitizeAPIError(err, fmt.Sprintf("Failed to revoke `$%s`", escapeMrkdwnCode(displayToken))), "Resource could not be revoked.")
	}
	log.Info("revoke succeeded")
	// Cascade the delete into the bot's channel policies: a destroyed resource
	// must not leave an orphaned `$alias` behind (one that still reports "already
	// bound" yet lists no resource). Best-effort and post-success — the resource
	// is already gone, so a sweep failure only leaves a recoverable orphan and
	// must not hide the completed revocation. Report any remaining bindings.
	cleanupNote := h.purgeResourceBindings(ctx, log, teamID, resourceID)
	// The teardown note rides on the SUCCESS branch only. A REPEAT revoke lands
	// here, not on the 404 branch — qurl-service answers 204 for an
	// already-revoked resource (RevokeQurl returns nil once the status is
	// already `revoked`) — and re-showing the note is right: the workloads it
	// names may well still be running. The 404 branch means "never owned, or a
	// typo'd id", where this workspace has no confirmation it ever ran anything,
	// so pointing the admin at teardown would be a guess.
	cardText := fmt.Sprintf("Revoked `$%s` and all its qURLs.\n\n%s", escapeMrkdwnCode(displayToken), revokeTeardownNote)
	auditDisplay := "Resource and all of its qURLs were revoked."
	if degradedReason != "" {
		log.Warn("revoke succeeded with incomplete lifecycle checks", "degraded_reason", degradedReason)
		cardText += "\n\n" + revokeLifecycleUncertainNote
		auditDisplay += " Lifecycle checks were incomplete."
	}
	return newActionCoreResult(true, cardText+cleanupNote, auditDisplay)
}

// purgeResourceBindings removes the just-revoked resourceID from every channel
// policy in teamID that still references it — both the allowed_resource_ids set
// and any alias_bindings entries (see [slackdata.Store.PurgeResourceFromChannel]).
// Without it, revoking a resource orphans the channel `$alias` bound to it: the
// alias stays "bound" (so set-alias refuses to reuse the name) yet resolves to a
// deleted resource (so `/qurl list` shows nothing) — a contradictory state a user
// can otherwise escape only by guessing the ghost alias and running
// `/qurl-admin unset-alias`.
//
// Best-effort: an AdminStore-nil deployment has no channel policies to sweep, and
// any read/write failure is logged and returned as a cleanup warning. The
// resource is already gone upstream, and a missed binding is recoverable.
// The caller supplies the escaped workspace/resource log context.
func (h *Handler) purgeResourceBindings(ctx context.Context, log *slog.Logger, teamID, resourceID string) string {
	if h.cfg.AdminStore == nil {
		return ""
	}
	channels, err := h.cfg.AdminStore.ChannelsForResource(ctx, teamID, resourceID)
	if err != nil {
		log.Log(ctx, storeErrorLogLevel(ctx, err, slog.LevelWarn), "revoke: channel-binding sweep failed; an orphaned alias may remain",
			"error", sanitizeLogValue(err.Error()))
		return revokeBindingsRemainNote
	}
	cleanupNote := ""
	for _, channelID := range channels {
		unbound, err := h.cfg.AdminStore.PurgeResourceFromChannel(ctx, teamID, channelID, resourceID)
		var conflict *ddbtypes.ConditionalCheckFailedException
		// The store maps a row-level transaction condition failure to CCFE.
		// Retry that row race once; workspace authorization failures stay errors.
		if errors.As(err, &conflict) {
			unbound, err = h.cfg.AdminStore.PurgeResourceFromChannel(ctx, teamID, channelID, resourceID)
		}
		if err != nil {
			log.Log(ctx, storeErrorLogLevel(ctx, err, slog.LevelWarn), "revoke: failed to purge resource from a channel; an orphaned alias may remain",
				"error", sanitizeLogValue(err.Error()), "channel_id", sanitizeLogValue(channelID))
			cleanupNote = revokeBindingsRemainNote
			continue
		}
		if len(unbound) > 0 {
			log.Info("revoke: unbound orphaned channel aliases",
				"channel_id", sanitizeLogValue(channelID), "aliases", unbound)
		}
	}
	return cleanupNote
}

// handleListRevokeClick handles the admin-only red "Revoke" button on a
// `/qurl list` row. Slack's confirm dialog has already gated the click, so this
// fires only after the admin confirmed. It acks within Slack's interaction
// window and revokes on the async pool, posting the outcome to the
// interaction's response_url — the list message itself is left intact (revoked
// tunnels drop on the next `/qurl list`). The resource is identified by the
// button's value snapshot (the already-resolved resource_id + `$<token>`), so
// no slug re-resolution is needed.
//
// The MUTATION is re-gated against CheckAdmin even though the button only
// renders for admins — a destructive block_action shouldn't trust the
// render-time gate alone; mirror handleTunnelEditSubmission's submit-time
// re-check.
func (h *Handler) handleListRevokeClick(w http.ResponseWriter, payload *interactionPayload, action interactionAction) {
	log := slog.With(
		"command", "list_revoke_tunnel",
		"team_id", slacklog.ID(payload.Team.ID),
		"user_id", slacklog.ID(payload.User.ID),
		"channel_id", slacklog.ID(payload.Channel.ID),
	)
	responseURL := payload.ResponseURL

	snapshot, err := parseTunnelRevokeButtonValue(action.Value)
	if err != nil || snapshot.ResourceID == "" {
		// Our own button always carries a valid snapshot, so this is
		// defense-in-depth. h.Go (not the async pool) keeps the ack prompt and
		// can't deepen pool saturation.
		log.Warn("list revoke: unparseable button value", "error", err)
		h.Go(func() { _ = h.postResponse(log, responseURL, ":warning: "+commonRevokeFailedMessage) })
		respondJSON(w, http.StatusOK, map[string]any{})
		return
	}

	teamID, userID := payload.Team.ID, payload.User.ID
	if !h.startAsyncWorker(log, func(ctx context.Context, log *slog.Logger) {
		// Mutation gate, fail-closed and bounded off h.baseCtx. (AdminStore is
		// unreachable-nil in practice — the Revoke button only renders when
		// listCallerCanEdit passes — but requireAdminForClick fails safe anyway.)
		authorization, allowed := h.requireAdminForClick(log, responseURL, teamID, userID, "this command is admin-only")
		if !allowed {
			return
		}
		_ = h.postResponse(log, responseURL, h.revokeResource(authorization.Context(ctx), log, teamID, userID, snapshot.ResourceID, snapshot.Token))
	}) {
		log.Warn("async pool saturated — dropping list Revoke click")
		h.Go(func() { _ = h.postResponse(log, responseURL, ackBusy) })
	}
	respondJSON(w, http.StatusOK, map[string]any{})
}

const revokeBindingsRemainNote = "\n\n:warning: Channel bindings may remain because local cleanup did not complete. Contact your qURL operator to finish cleanup."
