package internal

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Block Kit wiring for the `/qurl uninstall` confirmation.
//
// The teardown clears this workspace's qURL configuration — the admin list, the
// per-channel resource access set, and channel aliases — and those rows live
// only in this app's own tables, keyed by Slack team id. Nothing upstream can
// rebuild them. So the destructive step sits behind Slack's native confirm
// dialog rather than firing on the bare verb, matching the posture `/qurl-admin
// revoke` already uses for a destructive action.
const (
	uninstallConfirmActionID          = "uninstall_confirm"
	uninstallConfirmTTL               = 5 * time.Minute
	uninstallConfirmClockSkew         = 30 * time.Second // Cards may be rendered and checked by different replicas.
	uninstallConfirmationSeparator    = "|"
	uninstallLocalOnlyConfirmActionID = "uninstall_local_only_confirm"

	// uninstallConfirmFallbackText is the notification/fallback string for the
	// blocks message; Slack requires non-empty text alongside blocks.
	uninstallConfirmFallbackText = "Confirm disconnecting qURL from this workspace"
	// uninstallConfirmButtonLabel is deliberately the verb, not "Yes": the
	// dialog's own copy carries the consequence.
	uninstallConfirmButtonLabel = "Disconnect qURL"
	// uninstallPurgeIDSeparator joins the resolved purge partitions inside the
	// button value. Slack team/enterprise ids never contain it.
	uninstallPurgeIDSeparator = ","
)

// uninstallConfirmBlocks renders the confirmation card. The copy states what is
// cleared and what is not: "uninstall" reads like it deletes the customer's
// protected resources, and it does not — they live on the qURL account, not in
// Slack. It also names `--rotate`, because refreshing a key or picking up new
// scopes is the far more common intent and does not touch this configuration.
func uninstallConfirmBlocks(command string, purgeWorkspaceIDs []string, now time.Time, localOnly bool) []any {
	adminCommand := command + adminCommandSuffix
	actionID := uninstallConfirmActionID
	warning := ""
	dialog := "This clears this workspace's admin list, channel access, and channel aliases. Your protected resources are not affected."
	if localOnly {
		actionID = uninstallLocalOnlyConfirmActionID
		warning = "*Local-only disconnect: the upstream qURL API key will NOT be revoked and may still be live.* Revoke it separately through qURL key management or your operator.\n\n"
		dialog += " The upstream qURL API key will NOT be revoked and may still be live."
	}
	value := strconv.FormatInt(now.Add(uninstallConfirmTTL).Unix(), 10) + uninstallConfirmationSeparator + strings.Join(purgeWorkspaceIDs, uninstallPurgeIDSeparator)

	return []any{
		sectionBlock(warning + "*Disconnect qURL from this workspace?*\n\n" +
			"This clears this workspace's qURL configuration:\n" +
			"• Admin list — everyone added with `" + adminCommand + " add`\n" +
			"• Channel access — which resources are available in which channel\n" +
			"• Channel aliases — the `$name` shortcuts bound in each channel"),
		sectionBlock("Your protected resources and qURL Connectors are *not* affected — they stay on your qURL account. Reconnecting with `" + command + " setup <email>` restores the connection; channel access and aliases must be set up again."),
		contextBlock("This confirmation expires after 5 minutes."),
		contextBlock("To refresh this workspace's qURL key or pick up new scopes, use `" + command + " setup <email> --rotate` instead. That keeps this configuration."),
		actionsBlock(withConfirmDialog(
			dangerButtonElement(uninstallConfirmButtonLabel, actionID, value),
			"Disconnect qURL?",
			dialog,
			"Disconnect",
		)),
	}
}

// Old cards must not disconnect a workspace after the caller has walked away.
// Slack signs this value again on click; the current owner/admin gate still runs.
func uninstallConfirmationScope(value string, now time.Time) (string, bool) {
	expires, scope, ok := strings.Cut(value, uninstallConfirmationSeparator)
	if !ok || scope == "" {
		return "", false
	}
	expiresAt, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || expiresAt <= now.Unix() || expiresAt > now.Add(uninstallConfirmTTL+uninstallConfirmClockSkew).Unix() {
		return "", false
	}
	return scope, true
}

// uninstallPurgeIDsForClick re-validates the partitions the confirmation card
// carried. The value round-trips through Slack (which signs the interaction), so
// it cannot be forged, but it is still echoed input: constrain it to the ids
// this very interaction is authenticated for, so a replayed card can never point
// the purge beyond the team and (for Grid) enterprise authenticated by this
// interaction. Falls back to the
// payload's own team id when nothing survives validation.
//
// It also returns what it dropped. Dropping is the fail-safe direction
// (under-purge, never cross-workspace over-purge), but an Enterprise Grid org
// install whose click payload omits the `enterprise` object would silently leave
// that partition behind on tables with no restore path — so the caller logs it
// rather than letting it pass unnoticed.
//
// TODO(upstream-contract): this relies on Slack populating `enterprise` on a
// block_actions payload for the same install whose slash payload carried
// is_enterprise_install=true. If that stops holding, the dropped-partition
// warning below is the signal.
func uninstallPurgeIDsForClick(value, teamID, enterpriseID string) (purge, dropped []string) {
	allowed := map[string]struct{}{}
	for _, id := range []string{teamID, enterpriseID} {
		if id = strings.TrimSpace(id); id != "" {
			allowed[id] = struct{}{}
		}
	}
	var ids, rejected orderedIDSet
	for _, raw := range strings.Split(value, uninstallPurgeIDSeparator) {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := allowed[id]; !ok {
			rejected.add(id)
			continue
		}
		ids.add(id)
	}
	if ids.empty() {
		ids.add(teamID)
	}
	return ids.ids, rejected.ids
}

// handleUninstallConfirmClick performs the teardown after the admin confirms.
// Ack fast, re-gate on the async worker, deliver via response_url — the same
// shape as the `/qurl list` Revoke button. The authorization re-check is the
// real mutation boundary: the card is an ephemeral only its requester can see,
// but a click must never be trusted on the strength of having rendered a button.
func (h *Handler) handleUninstallConfirmClick(w http.ResponseWriter, payload *interactionPayload, action interactionAction) {
	localOnly := action.ActionID == uninstallLocalOnlyConfirmActionID
	log := slog.With(
		"command", "uninstall_confirm",
		"local_only", localOnly,
		"team_id", sanitizeLogValue(payload.Team.ID),
		"enterprise_id", sanitizeLogValue(payload.Enterprise.ID),
		"user_id", sanitizeLogValue(payload.User.ID),
	)
	responseURL := payload.ResponseURL
	teamID, userID := payload.Team.ID, payload.User.ID

	if !h.startAsyncWorker(log, func(ctx context.Context, log *slog.Logger) {
		// Authorization refusals retain the card. Expired cards and completed
		// teardowns consume it so a dead card cannot be clicked again.
		if !h.requireUninstallAdminOrOwnerForClick(ctx, log, responseURL, teamID, userID) {
			return
		}
		scope, fresh := uninstallConfirmationScope(action.Value, h.now())
		if !fresh {
			log.Info("uninstall confirm: expired or malformed confirmation")
			_ = h.replaceOriginalResponse(log, responseURL, "This disconnect confirmation has expired. Run the uninstall command again to review and confirm the disconnect.")
			return
		}
		purgeIDs, droppedIDs := uninstallPurgeIDsForClick(scope, teamID, payload.Enterprise.ID)
		reply, purgeScheduled := h.uninstallWorkspaceReply(ctx, teamID, userID, purgeIDs, localOnly)
		if purgeScheduled && len(droppedIDs) > 0 {
			// Only meaningful once a teardown has actually run — emitting this on
			// the ack path would raise cleanup_action_required for refused clicks
			// and for a saturated pool, where nothing was purged at all. Ids are
			// Slack team/enterprise identifiers, not secrets, and are what an
			// operator needs to finish the job.
			log.Warn("uninstall confirm: dropped purge partitions not authenticated by this click",
				"dropped_workspace_ids", sanitizeLogValue(strings.Join(droppedIDs, uninstallPurgeIDSeparator)),
				"cleanup_action_required", true,
			)
			// The admin is the one who would otherwise be surprised later, so say
			// it here too rather than only in the operator log.
			reply += "\n\n:warning: Some organization-level data for this install could not be verified from this click and was left in place. Contact your qURL operator to finish clearing it."
		}
		// replace_original consumes the confirmation card. Leaving it in place
		// would let a second click re-run the gate against the roster this
		// teardown just purged, telling the admin who ran it that they are not
		// an admin.
		_ = h.replaceOriginalResponse(log, responseURL, reply)
	}) {
		log.Warn("async pool saturated — dropping uninstall confirmation click")
		h.Go(func() { _ = h.postResponse(log, responseURL, ackBusy) })
	}
	respondJSON(w, http.StatusOK, map[string]any{})
}

// requireUninstallAdminOrOwnerForClick is requireUninstallAdminOrOwner's
// click-surface twin: same owner-or-admin rule, but it reports refusals over
// response_url instead of the slash writer, and fails closed on a store error.
func (h *Handler) requireUninstallAdminOrOwnerForClick(ctx context.Context, log *slog.Logger, responseURL, teamID, userID string) bool {
	if userID == "" || teamID == "" {
		_ = h.postResponse(log, responseURL, ":warning: missing team_id or user_id in the Slack interaction payload")
		return false
	}
	if !h.canAdvertiseUninstall() {
		log.Error("uninstall confirm: disconnect is unavailable")
		_ = h.postResponse(log, responseURL, ":warning: qURL uninstall is not available on this Secure Access Agent deployment.")
		return false
	}
	isAdmin, _, err := h.cfg.AdminStore.CheckAdmin(ctx, teamID, userID)
	if err != nil {
		log.Error("uninstall confirm: owner check failed", "error", err)
		_ = h.postResponse(log, responseURL, ":warning: failed to verify who connected qURL to this workspace (upstream error; see logs). Try again in a moment.")
		return false
	}
	if !isAdmin {
		log.Warn("uninstall confirm: non-admin denied")
		_ = h.postResponse(log, responseURL, ":warning: only the person who connected qURL to this workspace, or a qURL admin, can disconnect it.")
		return false
	}
	return true
}
