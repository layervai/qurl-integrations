package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/layervai/qurl-integrations/shared/client"
)

// listResourcesScanLimit is the per-page size for the `/v1/resources` fetches
// backing `/qurl list`, `/qurl aliases`, and the URL resource-alias fallback in
// `/qurl get`.
//
//   - `/qurl list` uses selected metadata. Producers without that route retain
//     the bounded catalog walk in [Handler.fetchAllowedResourcesLegacy].
//   - `/qurl aliases` and the `/qurl get` URL resource-alias fallback each scan
//     a SINGLE page. A bound/aliased resource_id past this page surfaces the
//     triage warning in [Handler.processAliases] (aliases) or is missed by the
//     get fallback / duplicate-alias ambiguity check (#590). A server-side type
//     filter (tracked in #531) would let those single-page surfaces drop to a
//     normal size.
const listResourcesScanLimit = 100

const (
	// listResourcesEmptyMessage is the friendly empty-state copy when no
	// protected resource is available in THIS channel. It avoids admin-only
	// tunnel setup terminology for ordinary users.
	listResourcesEmptyMessage = ":mag: No protected resources are available in this channel yet. Ask a Slack admin to set one up or make one available here."

	// listResourcesEmptyAdminMessage is shown only after a successful admin
	// check, so it can name the admin-only setup command and Edit recovery path.
	listResourcesEmptyAdminMessage = ":mag: No protected resources are available in this channel yet. Install one here with `/qurl-admin protect-connector <id>`, or make an existing resource available here from `/qurl list` → *Edit* in a channel where it already appears."
)

// listCreateButtonLabel is the text on the per-row "Create qURL" button.
// Clicking it creates a qURL for that row's resource — the same work
// as typing `/qurl get $<slug>`. (Brand spelling: lowercase q, uppercase URL.)
const listCreateButtonLabel = "Create qURL"

// listHeaderBlockText titles the interactive /qurl list. It rides on a `header`
// block, whose text object is plain_text — so the `:lock:` shortcode renders as
// an icon but there is no mrkdwn bold. The bold "*Protected Resources:*"
// form still leads the plain-text fallback `body`.
const listHeaderBlockText = ":lock: Protected Resources"

// listCreateButtonMaxRows caps how many tunnel rows /qurl list renders as
// interactive section+button blocks. Slack rejects a message with more
// than 50 blocks; the rendered shape is header (1) + N row sections +
// footer (1) + optional has-more note (1), so 45 rows tops out at 48 —
// 2 blocks of deliberate headroom against a future non-row block. A
// workspace with more tunnels than this degrades to the plain-text
// listing (every tunnel still visible — the text path has no block
// ceiling — just without the per-row button) rather than a message Slack
// would refuse to render. Tunnels are created deliberately (via `/qurl
// tunnel install`), so a real workspace is far below this; see
// [listResourcesScanLimit].
//
// NOTE: [listEditButtonMaxRows] is derived as this/2 to keep admin (2-block)
// rows under the same ceiling, so bumping this to an odd value or adding
// another always-on block erodes the edit path's 3-block margin — keep the
// 2*listEditButtonMaxRows+3 <= 50 invariant in mind when changing it.
const listCreateButtonMaxRows = 45

// listEditButtonLabel is the text on the admin-only "Edit" button rendered
// alongside "Create qURL" on each `/qurl list` row for qURL admins.
// Clicking it opens the TunnelEditModal pre-filled with the tunnel's Display
// Name and channel aliases.
const listEditButtonLabel = "Edit"

// listRevokeButtonLabel is the text on the admin-only red "Revoke" button
// rendered beside "Edit" on each `/qurl list` row. Clicking it (after the
// confirm dialog) revokes the row's resource and all of its qURLs.
const listRevokeButtonLabel = "Revoke"

// listEditButtonMaxRows caps how many rows may carry the per-row Edit button.
// An admin row renders TWO blocks (a section line + an actions block carrying
// Create qURL + Edit) versus one for the Create-only path, so it halves
// [listCreateButtonMaxRows]'s row budget — derived from it (not a separate
// magic number) so the two can't drift. At 22 rows the message is header (1) +
// 2N + footer (1) + optional has-more (1) = 47 blocks, under Slack's 50-block
// ceiling (invariant: 2*listEditButtonMaxRows + 3 <= 50). Past this, the per-row
// Edit button is dropped but Create qURL buttons still render (one block per
// row, like any caller's list); only past [listCreateButtonMaxRows] does the
// listing degrade to plain text.
const listEditButtonMaxRows = listCreateButtonMaxRows / 2

// slackButtonValueMaxBytes is Slack's documented cap on a button element's
// `value`. The Edit button carries a [tunnelEditButtonValue] JSON snapshot; if
// it would exceed this, the row falls back to a Create-only button (no Edit).
// The guard compares byte length, which is intentionally conservative against
// Slack's character cap (bytes >= runes) — so a multibyte Display Name in the
// snapshot can never slip past it. Don't "fix" this to rune-counting; that
// would loosen the guard.
const slackButtonValueMaxBytes = 2000

const (
	commonListResourcesFailedPrefix = "Failed to list qURL resources"
	listResourcesFailedLogMessage   = "list: list resources failed"
)

// tunnelEditButtonValue is the JSON snapshot carried on a `/qurl list` Edit
// button's `value`, so opening the edit modal needs no extra upstream read
// (keeping it inside Slack's ~3s trigger_id window). Short JSON keys keep it
// under [slackButtonValueMaxBytes]. Aliases is the EXTRA-alias set — the
// channel aliases bound to this tunnel other than the row's primary Token — so
// the modal never offers to unbind the tunnel's own canonical name.
type tunnelEditButtonValue struct {
	ResourceID   string   `json:"r"`
	Token        string   `json:"t"`
	DisplayName  string   `json:"d,omitempty"`
	Aliases      []string `json:"a,omitempty"`
	ResourceType string   `json:"y,omitempty"`
}

// buildTunnelEditButtonValue marshals a connector row's edit snapshot.
// boundAliases is the full channel-alias set for the resource; the primary
// token is excluded (the modal manages only the extra aliases). Returns ("",
// false) when the marshaled value would exceed Slack's button-value cap, so the
// caller renders a Create-only button instead.
func buildTunnelEditButtonValue(resourceID, token, displayName string, boundAliases []string) (string, bool) {
	return buildResourceEditButtonValue(&client.Resource{ResourceID: resourceID, Type: client.ResourceTypeTunnel, Description: displayName}, token, boundAliases)
}

// buildResourceEditButtonValue marshals a protected-resource edit snapshot for
// the admin /qurl list row. URL resources share the same edit/revoke affordance
// as qURL Connector resources: display name, channel aliases, and channel
// availability all reconcile through the same resource_id-backed paths.
func buildResourceEditButtonValue(resource *client.Resource, token string, boundAliases []string) (string, bool) {
	if resource == nil {
		return "", false
	}
	resourceType := resource.Type
	if isURLResource(resource) {
		resourceType = client.ResourceTypeURL
	}
	v := tunnelEditButtonValue{
		ResourceID:   resource.ResourceID,
		Token:        token,
		DisplayName:  resource.Description,
		Aliases:      aliasesExcluding(boundAliases, token),
		ResourceType: resourceType,
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) > slackButtonValueMaxBytes {
		return "", false
	}
	return string(b), true
}

// tunnelRevokeButtonValue is the JSON snapshot on a `/qurl list` Revoke
// button's `value`: the resolved resource_id (what DELETE /v1/resources/{id}
// needs — the list already resolved the slug, so the click handler doesn't
// re-resolve) and the row's `$<token>` (for the reply + confirm copy). Far
// smaller than the Edit snapshot, so it never approaches the value cap.
type tunnelRevokeButtonValue struct {
	ResourceID string `json:"r"`
	Token      string `json:"t"`
}

// buildTunnelRevokeButtonValue marshals a row's revoke snapshot. Returns
// ("", false) if it would exceed Slack's button-value cap (unreachable in
// practice — two short fields — but mirrors buildTunnelEditButtonValue so the
// caller can drop the button rather than emit an oversized one).
func buildTunnelRevokeButtonValue(resourceID, token string) (string, bool) {
	b, err := json.Marshal(tunnelRevokeButtonValue{ResourceID: resourceID, Token: token})
	if err != nil || len(b) > slackButtonValueMaxBytes {
		return "", false
	}
	return string(b), true
}

// parseTunnelRevokeButtonValue is the inverse of buildTunnelRevokeButtonValue,
// used by handleListRevokeClick to recover the resource_id + token from a
// clicked button. Mirrors parseTunnelEditButtonValue.
func parseTunnelRevokeButtonValue(value string) (tunnelRevokeButtonValue, error) {
	var v tunnelRevokeButtonValue
	if err := json.Unmarshal([]byte(value), &v); err != nil {
		return tunnelRevokeButtonValue{}, err
	}
	return v, nil
}

// aliasesExcluding returns boundAliases without the primary token, preserving
// order. The token's binding is the tunnel's canonical channel name and is
// never managed through the edit modal.
func aliasesExcluding(boundAliases []string, token string) []string {
	out := make([]string, 0, len(boundAliases))
	for _, a := range boundAliases {
		if a != token {
			out = append(out, a)
		}
	}
	return out
}

// listCallerCanEdit reports whether the `/qurl list` caller should see the
// admin-only Edit button. It requires the full edit wiring — the modal opener
// (OpenView), the alias store (to reconcile bindings on submit), and the admin
// store (to gate) — plus the caller being a qURL admin. A CheckAdmin error
// hides the button (fail-closed for the affordance) WITHOUT failing the
// listing: the list still renders with Create qURL buttons. Runs on the async
// worker ctx, bounded by adminGateBudget like the other admin gates.
func (h *Handler) listCallerCanEdit(ctx context.Context, log *slog.Logger, teamID, userID string) bool {
	if h.cfg.OpenView == nil || h.aliasStore == nil || h.cfg.AdminStore == nil {
		return false
	}
	if teamID == "" || userID == "" {
		return false
	}
	gateCtx, cancel := context.WithTimeoutCause(ctx, adminGateBudget, errOptionalProbeDeadline)
	defer cancel()
	isAdmin, _, err := h.cfg.AdminStore.CheckAdmin(gateCtx, teamID, userID)
	if err != nil {
		log.Log(ctx, storeErrorLogLevel(gateCtx, err, slog.LevelDebug), "list: admin check for Edit button failed — hiding Edit", "error", sanitizeLogValue(err.Error()), "team_id", sanitizeLogValue(teamID))
		return false
	}
	return isAdmin
}

// listCallerIsAdmin is the fail-soft admin gate shared by the `/qurl list`
// empty-state copy selectors. It bounds the CheckAdmin read by adminGateBudget
// and returns false for a nil AdminStore, missing ids, or any read error
// (logged under purpose) — so the listing degrades to the non-admin copy rather
// than failing. It does NOT subsume [Handler.listCallerCanEdit], which fails the
// same way but also requires the Edit-modal wiring (OpenView + aliasStore)
// before the gate.
func (h *Handler) listCallerIsAdmin(ctx context.Context, log *slog.Logger, teamID, userID, purpose string) bool {
	if h.cfg.AdminStore == nil || teamID == "" || userID == "" {
		return false
	}
	gateCtx, cancel := context.WithTimeoutCause(ctx, adminGateBudget, errOptionalProbeDeadline)
	defer cancel()
	isAdmin, _, err := h.cfg.AdminStore.CheckAdmin(gateCtx, teamID, userID)
	if err != nil {
		log.Log(ctx, storeErrorLogLevel(gateCtx, err, slog.LevelDebug), "list: admin check failed — using non-admin copy", "purpose", purpose, "error", sanitizeLogValue(err.Error()), "team_id", sanitizeLogValue(teamID))
		return false
	}
	return isAdmin
}

// listResourcesEmptyMessageForCaller returns the empty-state copy for /qurl
// list. Non-admins never see the admin-only tunnel setup command. Admins get a
// direct setup hint, but only on a successful CheckAdmin read; failures degrade
// to the ordinary user copy so the list path stays fail-soft. This read happens
// only on the zero-resource path, where the extra hint changes the otherwise
// empty response without adding a per-row gate.
func (h *Handler) listResourcesEmptyMessageForCaller(ctx context.Context, log *slog.Logger, teamID, userID string) string {
	if !h.listCallerIsAdmin(ctx, log, teamID, userID, "empty-state hint") {
		return listResourcesEmptyMessage
	}
	return listResourcesEmptyAdminMessage
}

// listResourcesStaleMessageForCaller is the empty-state for a channel whose
// allow-set is non-empty but resolves to zero live resources: every bound
// resource was revoked or deleted, leaving orphaned `$alias` bindings. Unlike the
// generic [Handler.listResourcesEmptyMessageForCaller] "install one" copy — used
// when the channel has no policy at all — this NAMES the stale aliases and points
// at `/qurl-admin unset-alias`, so a user isn't sent to set up a new resource when
// the real fix is unbinding a ghost.
//
// It falls back to the generic empty state when no alias name can be surfaced (a
// stale exposure carried only by allowed_resource_ids, or a policy read failure):
// with no concrete `$alias` to name, the generic copy is the better guidance.
//
// unset-alias is admin-only, so the actionable verb is shown only to a bot admin;
// others get an admin handoff. The admin test is the shared [Handler.listCallerIsAdmin]
// gate (a direct CheckAdmin), NOT listCallerCanEdit — an admin on a deployment
// without the Edit-modal wiring can still run the slash command, so they should
// still see the fix. A nil store / missing ids / read error all degrade to the
// handoff copy (fail-soft).
func (h *Handler) listResourcesStaleMessageForCaller(ctx context.Context, log *slog.Logger, teamID, channelID, userID string) string {
	aliasesByResource := h.channelAliasesByResourceID(ctx, log, teamID, channelID)
	stale := make([]string, 0, len(aliasesByResource))
	for _, aliases := range aliasesByResource {
		stale = append(stale, aliases...)
	}
	if len(stale) == 0 {
		return h.listResourcesEmptyMessageForCaller(ctx, log, teamID, userID)
	}
	sort.Strings(stale)
	tokens := make([]string, len(stale))
	for i, a := range stale {
		tokens[i] = mrkdwnTokenSpan(a)
	}
	joined := strings.Join(tokens, ", ")
	// Singular/plural agreement so the copy reads naturally for one ghost alias
	// ("a stale alias … Clear it") and many ("stale aliases … Clear them").
	noun := "stale " + aliasNoun(len(stale))
	pronoun := "them"
	// With a single ghost, name it in the command so it's copy-pasteable (the
	// exact friction this empty-state fixes); with several, the bare verb avoids
	// an unwieldy command — the names are already listed above.
	unsetCmd := "`/qurl-admin unset-alias`"
	if len(stale) == 1 {
		noun = "a " + noun
		pronoun = "it"
		unsetCmd = "`/qurl-admin unset-alias $" + escapeMrkdwnCode(stale[0]) + "`"
	}

	if h.listCallerIsAdmin(ctx, log, teamID, userID, "stale-state hint") {
		return fmt.Sprintf(":mag: This channel has no live qURL resources — only %s (%s) left by a revoked or deleted resource. Clear %s with %s, then protect a new resource here.",
			noun, joined, pronoun, unsetCmd)
	}
	return fmt.Sprintf(":mag: This channel has no live qURL resources — only %s (%s) left by a revoked or deleted resource. Ask a Slack admin to clear %s with %s.",
		noun, joined, pronoun, unsetCmd)
}

// listFooterText is the guidance line under /qurl list when rendered as
// plain text — both the Block Kit fallback (`text`) and the visible
// message when the tunnel set is too large for per-row buttons (see
// [listCreateButtonMaxRows]). It names the typed path and the
// one-time-use default; the button path is named only in
// [listFooterButtons], shown when the buttons are actually present.
const listFooterText = "Rows that start with a `$...` token can be used with `/qurl get`; the `(alias: …)` entries are alternate names for the same resource in this channel. Run `/qurl get $token` to create a qURL link — it opens access once, then expires."

// listFooterButtons is the guidance line beneath the interactive /qurl
// list (the version with a per-row Create qURL button). It names BOTH
// ways to mint — tapping the button and the typed command — and the
// one-time-use default.
const listFooterButtons = "Tap *Create qURL* on any row with a button, or copy a `$...` token or alias and run `/qurl get`, to create a qURL link — it opens access once, then expires."

// handleListResources implements `/qurl list`. It lists the resources available
// in THIS channel: tunnel resources and URL resources. Each row with a usable
// token is copy-paste-ready for `/qurl get $<token>` without a manual lookup.
// Tunnel rows prefer their stable slug; URL rows prefer their resource alias,
// then a channel-bound alias when the resource has no alias.
//
// The listing is CHANNEL-SCOPED: a member sees only the tunnels in this
// channel's [slackdata.Store.ChannelScopedResourceIDs] set (the union of
// its `allowed_resource_ids` and `alias_bindings` values) — the same definition
// `/qurl get` mints against and `/qurl aliases` lists. A resource available in
// another channel does not appear here until an admin makes it available here
// via the Edit modal or a channel alias binding. This restores #234's
// per-channel disclosure (reverted in #459), but with the recoverable path
// #459 lacked:
// the empty state names the Edit-modal recovery flow, and the gate applies to
// admins too (an admin who wants a tunnel here grants channel access, rather than seeing
// every workspace tunnel from every channel). List, alias, and mint now share
// one channel-scoped definition, closing the former list/mint asymmetry
// (TODO(#460)).
func (h *Handler) handleListResources(w http.ResponseWriter, values url.Values) {
	h.runAsync(w, "list", values, func(ctx context.Context, log *slog.Logger) {
		h.processListResources(ctx, log, values)
	})
}

// listChannelScope resolves the channel allow-set that scopes /qurl list — the
// union of the channel's allowed_resource_ids and alias_bindings values, the
// SAME set `/qurl get` mints against. It handles every fail-closed
// short-circuit by posting the right message and returning proceed=false:
//
//   - empty channel_id (synthetic payload): refuse rather than fan out
//     workspace-wide — the disclosure this scoping closes. Mirrors /qurl aliases.
//   - AdminStore nil (no-DDB sandbox): the scope can't be computed, so fail
//     closed rather than disclose everything — same posture as aliases/get.
//   - allow-set read error: fail CLOSED (never fall back to an unscoped list).
//   - nothing protected here: the channel empty state, WITHOUT the upstream
//     ListResources call (the common case for a channel with no tunnels).
//
// On success it returns the non-empty allow-set and true.
func (h *Handler) listChannelScope(ctx context.Context, log *slog.Logger, responseURL, teamID, channelID, userID string) (map[string]struct{}, bool) {
	if channelID == "" {
		log.Warn("list: empty channel_id; refusing workspace-wide list")
		_ = h.postResponse(log, responseURL, ":warning: "+channelRequiredMessage)
		return nil, false
	}
	if h.cfg.AdminStore == nil {
		log.Warn("list: AdminStore is nil; cannot scope listing to channel")
		_ = h.postResponse(log, responseURL, ":warning: Admin features are not configured for this deployment.")
		return nil, false
	}
	allowed, err := h.cfg.AdminStore.ChannelScopedResourceIDs(ctx, teamID, channelID)
	if err != nil {
		log.Log(ctx, storeErrorLogLevel(ctx, err, slog.LevelWarn), "list: channel allow-set fetch failed — failing closed", "error", sanitizeLogValue(err.Error()), "team_id", sanitizeLogValue(teamID), "channel_id", sanitizeLogValue(channelID))
		_ = h.postResponse(log, responseURL, ":warning: "+serviceUnreachableMessage)
		return nil, false
	}
	if len(allowed) == 0 {
		_ = h.postResponse(log, responseURL, h.listResourcesEmptyMessageForCaller(ctx, log, teamID, userID))
		return nil, false
	}
	return allowed, true
}

// processListResources is the async-worker body for /qurl list.
func (h *Handler) processListResources(ctx context.Context, log *slog.Logger, values url.Values) {
	responseURL := values.Get(fieldResponseURL)
	teamID := values.Get(fieldTeamID)
	userID := strings.TrimSpace(values.Get(fieldUserID))
	channelID := values.Get(fieldChannelID)

	// Resolve the channel scope first. This handles every fail-closed
	// short-circuit (no channel, no AdminStore, read error, nothing exposed)
	// and, on the common "nothing protected here" path, avoids the upstream
	// ListResources call entirely.
	allowed, ok := h.listChannelScope(ctx, log, responseURL, teamID, channelID, userID)
	if !ok {
		return
	}

	c, err := h.authenticatedClient(ctx, teamID)
	if err != nil {
		log.Error("list: API key lookup failed", "error", sanitizeLogValue(err.Error()))
		_ = h.postResponse(log, responseURL, ":warning: "+authErrorMessage(err, values.Get(fieldCommand)))
		return
	}

	// `/qurl list` shows the channel's mintable resources — tunnels AND URL
	// resources — scoped to the channel allow-set, so every member sees exactly
	// the resources they could `/qurl get` here, no more. Selected metadata avoids
	// scanning the owner's catalog when a channel binding no longer resolves.
	resources, err := h.fetchAllowedResources(ctx, log, c, allowed)
	if err != nil {
		_ = h.postResponse(log, responseURL, ":warning: "+mapListResourcesError(log, teamID, err))
		return
	}

	if len(resources) == 0 {
		// The allow-set was non-empty (listChannelScope passed) yet nothing
		// resolved to a live resource: every referenced resource was revoked or
		// deleted, leaving orphaned `$alias` bindings. Name them and point at the
		// fix, rather than the generic "install one" copy that sends a user to set
		// up a new resource when the real fix is unbinding a ghost.
		_ = h.postResponse(log, responseURL, h.listResourcesStaleMessageForCaller(ctx, log, teamID, channelID, userID))
		return
	}

	// Map each resource_id to its channel-bound `$alias` shortcuts so each row
	// can show them next to the resource's primary token. The alias snapshot
	// must load before choosing tokens: channel aliases can shadow slugs. Built
	// before the sort, which keys on [resourceDisplayTokenForList], including tunnel
	// rows whose first bound alias becomes the primary token when they have no
	// intrinsic token — the sort key must match what the row renders.
	aliasMap := h.channelAliasesByResourceID(ctx, log, teamID, channelID)
	// listChannelScope already rejected missing AdminStore and empty channel.
	// Nil here means the second policy read failed, so tokens are unverified.
	if aliasMap == nil {
		_ = h.postResponse(log, responseURL, serviceUnreachableMessage)
		return
	}
	channelAliasOwners := channelAliasOwnersByAlias(aliasMap)
	sharedAliases := sharedResourceAliases(resources)
	tunnelSlugOwners := tunnelSlugOwnersBySlug(resources)

	// Precompute each row's display token once in a row model
	// rather than recomputing it inside the O(n log n) comparator below.
	rows := make([]resourceListRow, 0, len(resources))
	for i := range resources {
		aliases := aliasMap[resources[i].ResourceID]
		token, blockedAlias := resourceDisplayTokenForList(&resources[i], aliases, sharedAliases, channelAliasOwners, tunnelSlugOwners)
		rows = append(rows, resourceListRow{
			Resource:     resources[i],
			Aliases:      aliases,
			Token:        token,
			BlockedAlias: blockedAlias,
		})
	}

	// Stable order for two-call idempotency at the Slack ephemeral
	// surface — the server's pagination cursor implies an order but not a
	// stable one across re-queries. Tokenless rows (slug-less, alias-less —
	// the bare-resource_id "(no slug …)" rows) sort to the END so the
	// legible $slug/$alias tunnels lead rather than a wall of opaque
	// r_<id>s. Within each cohort, sort by the displayed token with
	// resource_id as a tiebreaker (so two rows sharing a token — a slug ==
	// another row's alias, or two tokenless rows — order deterministically
	// rather than inheriting the unstable upstream order). BEFORE formatting.
	sort.SliceStable(rows, func(i, j int) bool {
		ti, tj := rows[i].Token, rows[j].Token
		if (ti == "") != (tj == "") {
			return ti != "" // non-empty (legible) token sorts first
		}
		if ti != tj {
			return ti < tj
		}
		return rows[i].Resource.ResourceID < rows[j].Resource.ResourceID
	})

	// Render each resource as a section block carrying a "Create qURL"
	// accessory button (so a click mints the one-time link without the
	// user copy-pasting `/qurl get $token`), and in parallel build the
	// plain-text `body` Slack uses as the block fallback. useButtons is
	// false when the resource set exceeds Slack's per-message block ceiling
	// (see listCreateButtonMaxRows) — then only the text path renders.
	//
	// Admin callers (with the modal/alias/admin wiring present) also get an
	// Edit button per row. The list is ephemeral — only the caller sees it —
	// so gating the button on the caller's admin status is the whole access
	// boundary for the affordance; the mutation it opens is re-gated at
	// view_submission time (see handleTunnelEditSubmission).
	// Buttons render whenever the tunnel set fits the per-message block ceiling
	// (listCreateButtonMaxRows). An admin row carries an extra block (Edit lives
	// in its own actions block), so per-row Edit only fits under the halved
	// listEditButtonMaxRows budget. Past that an admin still gets the Create-only
	// buttons every caller gets — just no per-row Edit — rather than the whole
	// list collapsing to text (which would be a surprising admin-only regression
	// versus the same tunnel count for a non-admin).
	//
	// listCallerCanEdit costs a CheckAdmin read, so the size gate is checked
	// first (&& short-circuits): a list too large to carry Edit buttons skips the
	// read entirely, since the answer can't change the output.
	useButtons := len(rows) <= listCreateButtonMaxRows
	showEdit := len(rows) <= listEditButtonMaxRows &&
		h.listCallerCanEdit(ctx, log, teamID, userID)
	lines := make([]string, 0, len(rows))
	var blocks []any
	if useButtons {
		blockCap := len(rows) + 3
		if showEdit {
			blockCap = len(rows)*2 + 3
		}
		blocks = make([]any, 0, blockCap)
		blocks = append(blocks, headerBlock(listHeaderBlockText))
	}
	for i := range rows {
		row := &rows[i]
		line := formatResourceListLineWithToken(&row.Resource, row.Aliases, row.Token, row.BlockedAlias)
		lines = append(lines, line)
		if !useButtons {
			continue
		}
		blocks = appendResourceListBlocks(blocks, &row.Resource, row.Aliases, row.Token, row.BlockedAlias, showEdit)
	}

	body := "*Protected Resources:*\n" + strings.Join(lines, "\n") + "\n\n_" + listFooterText + "_"
	if useButtons {
		blocks = append(blocks, contextBlock(listFooterButtons))
	}

	if !useButtons {
		_ = h.postResponse(log, responseURL, body)
		return
	}
	_ = h.postResponseBlocks(log, responseURL, body, blocks)
}

type resourceListRow struct {
	Resource     client.Resource
	Aliases      []string
	Token        string
	BlockedAlias string
}

func appendResourceListBlocks(blocks []any, resource *client.Resource, aliases []string, token, blockedAlias string, showEdit bool) []any {
	// The block path renders a richer, multi-line section than the plain-text
	// fallback line: the `$id` bold on its own row, resource detail beneath it,
	// and a faint aliases line when present. It takes the precomputed display
	// token so the section can never name a different token than the row's button
	// mints against.
	sectionText := formatResourceListSectionWithToken(resource, aliases, token, blockedAlias)
	// Button values stay as the same token a user would paste into `/qurl get`.
	// We deliberately re-run get resolution on click instead of snapshotting a
	// resource_id here, so channel policy and URL alias ambiguity are checked at
	// click time too.
	// token is "" only for a resource with no `$<token>` that `/qurl get` (or a
	// button) could mint against — so that row gets no button.
	if token == "" {
		return append(blocks, sectionBlock(sectionText))
	}
	// Create qURL is the row's headline action. It renders as the primary
	// (filled) button ONLY when admin actions sit beside it, where primary
	// expresses the Create-over-Edit/Revoke hierarchy. A create-only row has
	// nothing to outrank, and a whole column of lone primaries reads as noise
	// (Slack advises using `primary` sparingly), so it gets a default-style
	// button. Admin rows pair Create qURL with Edit/Revoke in an actions block;
	// the Edit button carries the row's edit snapshot so opening the modal needs
	// no extra read. A snapshot too large for a button value falls through to the
	// Create-only accessory path below.
	if showEdit {
		if editVal, ok := buildResourceEditButtonValue(resource, token, aliases); ok {
			row := []map[string]any{
				primaryButtonElement(listCreateButtonLabel, listCreateQurlActionID, token),
				buttonElement(listEditButtonLabel, listEditTunnelActionID, editVal),
			}
			// Red "Revoke" beside Edit; the confirm dialog gates the destructive
			// action and the value carries the resolved resource_id so the click
			// handler needs no slug re-resolve.
			if revokeVal, ok := buildTunnelRevokeButtonValue(resource.ResourceID, token); ok {
				row = append(row, withConfirmDialog(
					dangerButtonElement(listRevokeButtonLabel, listRevokeTunnelActionID, revokeVal),
					"Revoke $"+escapeMrkdwnCode(token)+"?",
					revokeConfirmText,
					"Revoke",
				))
			}
			return append(blocks, sectionBlock(sectionText), actionsBlock(row...))
		}
	}
	return append(blocks, sectionWithAccessory(sectionText, buttonElement(listCreateButtonLabel, listCreateQurlActionID, token)))
}

// filterListableResources returns only live resources Slack can mint from the
// fetched page: tunnels and URL resources. Unknown/future resource types are
// dropped until the Slack get/list contract knows how to resolve and describe
// them.
//
// Revoked resources are dropped too. The list endpoint is status-visible for
// both active AND revoked rows (a revoke is a soft delete; the row is
// hard-deleted only after a retention window), so without this guard a revoked
// resource would keep appearing — with a "Create qURL" button that can't mint
// against it. A missing/empty status is treated as live, so the guard can only
// ever hide an explicitly revoked row.
func filterListableResources(resources []client.Resource) []client.Resource {
	out := make([]client.Resource, 0, len(resources))
	for i := range resources {
		if resourceTypeMintableFromSlack(&resources[i]) && resources[i].Status != client.StatusRevoked {
			out = append(out, resources[i])
		}
	}
	return out
}

func resourceTypeMintableFromSlack(r *client.Resource) bool {
	return isTunnelResource(r) || isURLResource(r)
}

func isTunnelResource(r *client.Resource) bool {
	return r.Type == client.ResourceTypeTunnel
}

// isURLResource treats empty-type target_url rows as URL resources to preserve
// legacy qurl-service responses until Type is guaranteed on every URL row.
func isURLResource(r *client.Resource) bool {
	return r.Type == client.ResourceTypeURL || (r.Type == "" && r.TargetURL != "")
}

// listMaxResourcePages bounds catalog work only for producers without metadata
// lookup. Missing bindings can reach this cap; they never authorize pruning.
const listMaxResourcePages = 50

const listMetadataConcurrency = 5

var errResourceMetadataUnavailable = errors.New("resource metadata route unavailable")

// fetchAllowedResources reads only channel-bound metadata. Missing IDs do not
// cause catalog scans or remove bindings: a later request can resolve them again.
// Old producers retain the bounded catalog walk until the metadata route is deployed.
func (h *Handler) fetchAllowedResources(ctx context.Context, log *slog.Logger, c *client.Client, allowed map[string]struct{}) ([]client.Resource, error) {
	resources, err := fetchResourceMetadata(ctx, log, c, allowed)
	if errors.Is(err, errResourceMetadataUnavailable) {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) {
			log.Debug("list: metadata route unavailable; using bounded catalog lookup", "status", apiErr.StatusCode)
		}
		return h.fetchAllowedResourcesLegacy(ctx, log, c, allowed)
	}
	if err != nil {
		return nil, err
	}
	return filterListableResources(resources), nil
}

// fetchResourceMetadata excludes legacy URL bindings and treats missing IDs as
// authoritative absences. Only an absent initial route permits catalog fallback;
// a later batch failure discards all partial results.
func fetchResourceMetadata(ctx context.Context, log *slog.Logger, c *client.Client, allowed map[string]struct{}) ([]client.Resource, error) {
	if len(allowed) == 0 {
		return []client.Resource{}, nil
	}
	ids := make([]string, 0, len(allowed))
	invalid := 0
	for id := range allowed {
		if isLegacyDirectURLBinding(id) {
			continue
		}
		if id == "" || strings.TrimSpace(id) != id || len(id) > client.ResourceBatchGetMaxIDBytes {
			invalid++
			continue
		}
		ids = append(ids, id)
	}
	if invalid > 0 {
		log.Warn("list: ignored malformed stored resource bindings", "count", invalid)
	}
	if len(ids) == 0 {
		return []client.Resource{}, nil
	}
	sort.Strings(ids)
	firstEnd := min(len(ids), client.ResourceBatchGetMaxIDs)
	first, err := c.BatchGetResources(ctx, ids[:firstEnd])
	if err != nil {
		var apiErr *client.APIError
		// TODO(upstream-contract): unknown IDs return 200 []; only an absent route uses 404/405.
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusMethodNotAllowed) {
			return nil, fmt.Errorf("%w: %w", errResourceMetadataUnavailable, err)
		}
		return nil, err
	}
	batches := (len(ids) + client.ResourceBatchGetMaxIDs - 1) / client.ResourceBatchGetMaxIDs
	results := make([][]client.Resource, batches)
	batchCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	results[0] = first
	sem := make(chan struct{}, listMetadataConcurrency)
	var wg sync.WaitGroup
launch:
	for batch := 1; batch < batches; batch++ {
		select {
		case sem <- struct{}{}:
		case <-batchCtx.Done():
			break launch
		}
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			defer func() { <-sem }()
			start := index * client.ResourceBatchGetMaxIDs
			resources, err := c.BatchGetResources(batchCtx, ids[start:min(start+client.ResourceBatchGetMaxIDs, len(ids))])
			if err != nil {
				cancel(err)
				return
			}
			results[index] = resources
		}(batch)
	}
	wg.Wait()
	if cause := context.Cause(batchCtx); cause != nil {
		return nil, cause
	}
	matched := make([]client.Resource, 0, len(ids))
	for _, resources := range results {
		matched = append(matched, resources...)
	}
	log.Debug("list: resource metadata lookup complete", "requested", len(ids), "returned", len(matched))
	return matched, nil
}

// fetchAllowedResourcesLegacy satisfies the full channel allow-set across pages (#590/#596/#599), up to the cap.
func (h *Handler) fetchAllowedResourcesLegacy(ctx context.Context, log *slog.Logger, c *client.Client, allowed map[string]struct{}) ([]client.Resource, error) {
	pending := make(map[string]struct{}, len(allowed))
	for id := range allowed {
		pending[id] = struct{}{}
	}
	matched := make([]client.Resource, 0, len(allowed))
	cursor := ""
	for page := 0; page < listMaxResourcePages; page++ {
		out, err := c.ListResources(ctx, client.ListResourcesInput{Limit: listResourcesScanLimit, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for i := range out.Resources {
			if _, ok := pending[out.Resources[i].ResourceID]; ok {
				delete(pending, out.Resources[i].ResourceID)
				matched = append(matched, out.Resources[i])
			}
		}
		// Stop once every exposed id is found, or the listing is exhausted.
		if len(pending) == 0 || !out.HasMore || out.NextCursor == "" {
			return filterListableResources(matched), nil
		}
		cursor = out.NextCursor
	}
	// Page cap reached with allow-set ids still unresolved — the backstop in
	// listMaxResourcePages. Not an expected path; surface it for operators. The
	// unresolved ids simply don't render (fail-safe, never a leak).
	log.Warn("list: resource-page cap reached before resolving every allow-set member",
		"pages", listMaxResourcePages, "unresolved", len(pending))
	return filterListableResources(matched), nil
}

// tunnelToken returns the resource-intrinsic `$<token>` for a tunnel.
// Precedence:
//
//  1. Slug — the stable, owner-scoped tunnel handle. `/qurl-admin
//     protect-connector <slug>` binds `$<slug>` as a channel alias, so the slug
//     pastes straight into `/qurl get $<slug>`. This is the common case
//     and the identifier we want to surface (never the opaque r_<id>).
//  2. Resource-level alias — fallback when a tunnel somehow carries no
//     slug but does have an alias.
//  3. "" — a slug-less, resource-alias-less tunnel has no intrinsic
//     `$<token>` the user can `get` (get is slug/alias-only now).
//     Vanishingly rare (tunnels are created with a slug). This function
//     stops at ""; the channel-alias promotion and the bare-resource_id
//     fallback both live downstream — in [tunnelDisplayToken] and
//     [formatTunnelListLine] respectively, not here.
func tunnelToken(r *client.Resource) string {
	if r.Slug != "" {
		return r.Slug
	}
	return r.Alias // "" when the tunnel has neither a slug nor an alias
}

// tunnelDisplayToken is the `$<token>` shown for a tunnel in /qurl list AND
// the key rows sort by — both go through this one function so the sort order
// matches what each row actually renders. It extends [tunnelToken] with
// channel-alias promotion: when a tunnel has no intrinsic token (slug-less,
// resource-alias-less) but a channel `$alias` binds to it, the first
// (lexically sorted) bound alias becomes the token. Returns "" only when
// there is no token at all — formatTunnelListLine then renders the bare
// resource_id.
//
// Surprise to note: because promotion picks the lexically-first bound alias,
// a slug-less tunnel's displayed identity can change if an admin later binds
// an alphabetically-earlier alias (e.g. `$zebra` → `$aardvark`). Rare —
// installs come with a slug — but documented so the flip isn't a mystery.
func tunnelDisplayToken(r *client.Resource, boundAliases []string) string {
	if t := tunnelToken(r); t != "" {
		return t
	}
	if len(boundAliases) > 0 {
		return boundAliases[0] // sorted by channelAliasesByResourceID
	}
	return ""
}

func resourceDisplayToken(r *client.Resource, boundAliases []string) string {
	if isURLResource(r) {
		return urlDisplayToken(r, boundAliases)
	}
	return tunnelDisplayToken(r, boundAliases)
}

// resourceDisplayTokenForList applies get precedence to the list snapshot.
// The click handler resolves the token again against current channel policy.
func resourceDisplayTokenForList(r *client.Resource, boundAliases []string, sharedResourceAliases map[string]struct{}, channelAliasOwners, tunnelSlugOwners map[string]string) (token, blockedAlias string) {
	if isURLResource(r) && r.Alias != "" {
		_, shared := sharedResourceAliases[r.Alias]
		owner, channelAliasExists := channelAliasOwners[r.Alias]
		channelAliasPointsHere := channelAliasExists && owner == r.ResourceID
		channelAliasPointsElsewhere := channelAliasExists && owner != r.ResourceID
		slugOwner, slugExists := tunnelSlugOwners[r.Alias]
		tunnelSlugPointsElsewhere := slugExists && slugOwner != r.ResourceID
		// Mirror /qurl get precedence: a channel alias pointing here makes the
		// token safe, a channel alias pointing elsewhere wins over this row, and
		// tunnel slugs or shared URL aliases would make the token resolve away
		// from (or ambiguously among) URL rows.
		if ((shared || tunnelSlugPointsElsewhere) && !channelAliasPointsHere) || channelAliasPointsElsewhere {
			if token := firstAliasOtherThan(boundAliases, r.Alias); token != "" {
				return token, r.Alias
			}
			return "", r.Alias
		}
	}
	token = resourceDisplayToken(r, boundAliases)
	if isTunnelResource(r) && token != "" {
		owner, found := channelAliasOwners[token]
		if !found {
			owner, found = tunnelSlugOwners[token]
		}
		// Channel aliases win over slugs; an unbound tunnel resource alias
		// is not part of get's URL-only resource-alias fallback.
		shadowed := found && owner != r.ResourceID
		unboundResourceAlias := !found && r.Slug == "" && r.Alias != "" && token == r.Alias
		if shadowed || unboundResourceAlias {
			// Both alias inputs come from the same resource-keyed policy snapshot.
			return firstAliasOtherThan(boundAliases, token), token
		}
	}
	return token, ""
}

func tunnelSlugOwnersBySlug(resources []client.Resource) map[string]string {
	owners := make(map[string]string)
	for i := range resources {
		if isTunnelResource(&resources[i]) && resources[i].Slug != "" {
			owners[resources[i].Slug] = resources[i].ResourceID
		}
	}
	return owners
}

func firstAliasOtherThan(aliases []string, blocked string) string {
	for _, alias := range aliases {
		if alias != blocked {
			return alias
		}
	}
	return ""
}

func channelAliasOwnersByAlias(aliasMap map[string][]string) map[string]string {
	owners := make(map[string]string)
	for resourceID, aliases := range aliasMap {
		for _, alias := range aliases {
			owners[alias] = resourceID
		}
	}
	return owners
}

func sharedResourceAliases(resources []client.Resource) map[string]struct{} {
	counts := make(map[string]int)
	for i := range resources {
		if isURLResource(&resources[i]) && resources[i].Alias != "" {
			counts[resources[i].Alias]++
		}
	}
	shared := make(map[string]struct{})
	for alias, count := range counts {
		if count > 1 {
			shared[alias] = struct{}{}
		}
	}
	return shared
}

func urlDisplayToken(r *client.Resource, boundAliases []string) string {
	if r.Alias != "" {
		return r.Alias
	}
	if len(boundAliases) > 0 {
		return boundAliases[0]
	}
	return ""
}

func formatResourceListLineWithToken(r *client.Resource, boundAliases []string, token, blockedAlias string) string {
	if isURLResource(r) {
		return formatURLListLineWithToken(r, boundAliases, token, blockedAlias)
	}
	return formatTunnelListLine(r, boundAliases, token, blockedAlias)
}

// formatTunnelListLine renders one tunnel resource as a single text
// line in /qurl list output:
//
//   - Slug only:           • `$<slug>`
//   - With bound aliases:  • `$<slug>` (aliases: `$<alias>`, `$<alias2>`)
//   - With description:    • `$<slug>` → <description>
//
// The primary token is [tunnelDisplayToken] (slug-first; never the opaque
// r_<id>). `boundAliases` are the channel `$alias` names that resolve
// to this tunnel in `/qurl get` — a tunnel can have several. They render
// as "(alias: …)" / "(aliases: …)" so the user sees every name that works,
// EXCLUDING the primary token itself (the install flow binds `$<slug>` as a
// channel alias, so the slug would otherwise appear twice). The token-in-backticks
// shape lets Slack render each as inline code. There is no `(tunnel)` label
// or `[slug:...]` fragment — the whole list is tunnels and the token IS the
// slug. An em-dash joins to the tunnel's Display Name.
//
// A slug-less, resource-alias-less tunnel with a bound channel `$alias` has
// that alias promoted to the primary token (by [tunnelDisplayToken]) so the
// row shows a name the user can `get` against — rather than a bare
// resource_id labeled "(no slug set)" sitting next to an "(also `$alias`)"
// that advertises a usable token. With no bound alias either, the tunnel has
// no token `/qurl get` can accept at all (the opaque resource_id isn't an
// alias-shaped token), so the row renders the bare resource_id WITHOUT a `$`
// sigil and spells out that it's not usable from Slack until an admin sets a
// slug — keeping the "copy a token and get it" promise honest.
//
// An em-dash joins the id to the tunnel's Display Name. The Display Name
// reuses the resource description field (see handleSetDisplayName) and is
// always set — install seeds a default and admins refine it with
// `/qurl-admin set-display-name` — so it normally renders. The empty guard
// is defensive only.
func formatTunnelListLine(r *client.Resource, boundAliases []string, token, blockedAlias string) string {
	var line string
	if token == "" {
		if blockedAlias != "" {
			line = "• " + mrkdwnCodeSpan(r.ResourceID) + " (ID " + mrkdwnTokenSpan(blockedAlias) + " cannot select this resource here — ask your Slack admin to set a channel alias)"
		} else {
			line = "• " + mrkdwnCodeSpan(r.ResourceID) + " (no ID — ask your Slack admin to set one)"
		}
	} else {
		line = "• " + mrkdwnTokenSpan(token)
		if blockedAlias != "" {
			line += " (ID " + mrkdwnTokenSpan(blockedAlias) + " cannot select this resource here)"
		}
	}
	if extras := extraAliasTokens(boundAliases, token); len(extras) > 0 {
		line += " (" + aliasNoun(len(extras)) + ": " + strings.Join(extras, ", ") + ")"
	}
	// Show the tunnel's Display Name next to the id. The description field
	// doubles as the Display Name (see handleSetDisplayName) and is always
	// set, so this normally renders; the empty guard is defensive only (an
	// upstream returning a blank description shouldn't dangle an em-dash).
	if r.Description != "" {
		line += " — " + escapeMrkdwnText(r.Description)
	}
	return line
}

func formatURLListLineWithToken(r *client.Resource, boundAliases []string, token, blockedAlias string) string {
	var line string
	if token == "" {
		if blockedAlias != "" {
			line = "• " + mrkdwnCodeSpan(r.ResourceID) + " (alias " + mrkdwnTokenSpan(blockedAlias) + " is ambiguous here — ask your Slack admin to set a channel alias)"
		} else {
			line = "• " + mrkdwnCodeSpan(r.ResourceID) + " (no alias — ask your Slack admin to set one)"
		}
	} else {
		line = "• " + mrkdwnTokenSpan(token)
		if blockedAlias != "" {
			line += " (resource alias " + mrkdwnTokenSpan(blockedAlias) + " is shadowed here)"
		}
		if extras := extraAliasTokens(boundAliases, token); len(extras) > 0 {
			line += " (" + aliasNoun(len(extras)) + ": " + strings.Join(extras, ", ") + ")"
		}
	}
	if r.Description != "" {
		line += " — " + escapeMrkdwnText(r.Description)
	}
	return line
}

func formatResourceListSectionWithToken(r *client.Resource, boundAliases []string, token, blockedAlias string) string {
	if isURLResource(r) {
		return formatURLListSectionWithToken(r, boundAliases, token, blockedAlias)
	}
	return formatTunnelListSection(r, boundAliases, token, blockedAlias)
}

// formatTunnelListSection renders one tunnel as the mrkdwn body of a `section`
// block for the interactive /qurl list. It lays the row out for buttons rather
// than a plain line: the `$id` bold on its own row, the Display Name beneath
// it, and a faint "aliases:" line when extra channel aliases are bound. `token`
// is the row's precomputed display token (see [tunnelDisplayToken]) — the same
// value the row's button mints against, so the section can't name a different
// one. The plain-text fallback (and notifications) still use
// [formatTunnelListLine]; this richer form is block-only. A slug-less,
// alias-less tunnel has an empty token, so it renders the bare resource_id,
// keeps the Display Name (the only human-readable handle such a row has), and
// spells out that it can't be used until an admin sets an ID — matching the
// fallback's "(no ID …)" honesty, which also retains the Display Name.
func formatTunnelListSection(r *client.Resource, boundAliases []string, token, blockedAlias string) string {
	var b strings.Builder
	if token == "" {
		b.WriteString("*" + mrkdwnCodeSpan(r.ResourceID) + "*")
		if r.Description != "" {
			b.WriteString("\n" + escapeMrkdwnText(r.Description))
		}
		if blockedAlias != "" {
			b.WriteString("\n_ID " + mrkdwnTokenSpan(blockedAlias) + " cannot select this resource here — ask your Slack admin to set a channel alias._")
		} else {
			b.WriteString("\n_No ID set — ask your Slack admin to set one._")
		}
		return b.String()
	}
	b.WriteString("*" + mrkdwnTokenSpan(token) + "*")
	if blockedAlias != "" {
		b.WriteString("\n_ID " + mrkdwnTokenSpan(blockedAlias) + " cannot select this resource here._")
	}
	if r.Description != "" {
		b.WriteString("\n" + escapeMrkdwnText(r.Description))
	}
	if extras := extraAliasTokens(boundAliases, token); len(extras) > 0 {
		b.WriteString("\n_" + aliasNoun(len(extras)) + ":_ " + strings.Join(extras, ", "))
	}
	return b.String()
}

func formatURLListSectionWithToken(r *client.Resource, boundAliases []string, token, blockedAlias string) string {
	var b strings.Builder
	if token == "" {
		b.WriteString("*" + mrkdwnCodeSpan(r.ResourceID) + "*")
		if blockedAlias != "" {
			b.WriteString("\n_Alias " + mrkdwnTokenSpan(blockedAlias) + " is ambiguous here — ask your Slack admin to set a channel alias._")
		} else {
			b.WriteString("\n_No alias set — ask your Slack admin to set one._")
		}
	} else {
		b.WriteString("*" + mrkdwnTokenSpan(token) + "*")
		if blockedAlias != "" {
			b.WriteString("\n_Resource alias " + mrkdwnTokenSpan(blockedAlias) + " is shadowed here._")
		}
	}
	if r.Description != "" {
		b.WriteString("\n" + escapeMrkdwnText(r.Description))
	}
	if token != "" {
		if extras := extraAliasTokens(boundAliases, token); len(extras) > 0 {
			b.WriteString("\n_" + aliasNoun(len(extras)) + ":_ " + strings.Join(extras, ", "))
		}
	}
	return b.String()
}

// aliasNoun returns "alias" or "aliases" to agree with n. Shared by the
// plain-text and block list formatters so the singular/plural rule lives in one
// place.
func aliasNoun(n int) string {
	if n == 1 {
		return "alias"
	}
	return "aliases"
}

// extraAliasTokens returns the channel-bound aliases other than the row's
// primary token, each wrapped as a mrkdwn `$alias` code span and preserving
// order. It layers display formatting over [aliasesExcluding] so the "exclude
// the primary token" rule has a single home. Shared by the plain-text
// [formatTunnelListLine] and the block [formatTunnelListSection] so the two
// can't drift on which aliases a row advertises.
func extraAliasTokens(boundAliases []string, token string) []string {
	// Mutates the slice in place — safe only because aliasesExcluding returns a
	// freshly make-allocated slice, never a sub-slice of boundAliases. Preserve
	// that contract if aliasesExcluding ever changes, or the caller's
	// boundAliases (and the edit-button alias snapshot) would be corrupted.
	extras := aliasesExcluding(boundAliases, token)
	for i, a := range extras {
		extras[i] = mrkdwnTokenSpan(a)
	}
	return extras
}

func mrkdwnTokenSpan(token string) string {
	return "`$" + escapeMrkdwnCode(token) + "`"
}

func mrkdwnCodeSpan(text string) string {
	return "`" + escapeMrkdwnCode(text) + "`"
}

// channelAliasesByResourceID returns the verified channel aliases grouped by
// resource. Nil means unavailable; a non-nil empty map is a successful read.
// List needs this snapshot for token ownership as well as alias display.
// This keeps the existing second GetItem after the membership read; it adds
// no store or upstream calls.
func (h *Handler) channelAliasesByResourceID(ctx context.Context, log *slog.Logger, teamID, channelID string) map[string][]string {
	if h.cfg.AdminStore == nil || channelID == "" {
		return nil
	}
	entries, err := h.cfg.AdminStore.GetChannelPolicy(ctx, teamID, channelID)
	if err != nil {
		log.Log(ctx, storeErrorLogLevel(ctx, err, slog.LevelWarn), "list: channel-policy fetch for alias display failed",
			"error", err, "team_id", sanitizeLogValue(teamID), "channel_id", sanitizeLogValue(channelID))
		return nil
	}
	out := make(map[string][]string)
	for i := range entries {
		if entries[i].Alias != "" && entries[i].ResourceID != "" {
			out[entries[i].ResourceID] = append(out[entries[i].ResourceID], entries[i].Alias)
		}
	}
	for id := range out {
		sort.Strings(out[id])
	}
	return out
}

// mapListResourcesError surfaces a friendly user-facing error for
// /qurl list failures. Auth-class (401/403) maps to authFailureMessage;
// 429 gets specific retry-after guidance; 5xx maps to retry-friendly
// service-unreachable copy; other APIError statuses use generic
// list-failed copy so permanent-class errors don't masquerade as
// transport outages. Raw APIError text MUST NOT reach Slack — it carries
// internal codes that are operator-grade, not user-grade.
func mapListResourcesError(log *slog.Logger, teamID string, err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		log.Warn(listResourcesFailedLogMessage, withRequestIDAttr(apiErr.RequestID, "error", sanitizeLogValue(err.Error()), "team_id", sanitizeLogValue(teamID), "status", apiErr.StatusCode, "code", sanitizeLogValue(apiErr.Code))...)
		if apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden {
			return authFailureMessage
		}
		if apiErr.StatusCode == http.StatusTooManyRequests {
			return rateLimitMessage(time.Duration(apiErr.RetryAfter)*time.Second, apiErr.RequestID)
		}
		if apiErr.StatusCode >= 500 && apiErr.StatusCode < 600 {
			return serviceUnreachableMessageWith(apiErr)
		}
		return listResourcesFailedMessage(apiErr.RequestID)
	}
	log.Warn(listResourcesFailedLogMessage, "error", err, "team_id", sanitizeLogValue(teamID))
	return serviceUnreachableMessage
}

func listResourcesFailedMessage(requestID string) string {
	return appendSlackReference(commonListResourcesFailedPrefix, requestID) + "."
}
