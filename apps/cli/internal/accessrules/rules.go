// Package accessrules defines versionless named admission presets.
package accessrules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/layervai/qurl-go/qurl"
)

// MaxVersion is the largest interoperable integer revision.
const MaxVersion int64 = 1<<53 - 1

// MaxBytes bounds library and definition input before decoding.
const MaxBytes = 256 << 10

// MaxItems bounds one custom library.
const MaxItems = 100

const fieldEmailDomain = "email_domain"

// Policy modes and synchronization states are shared bridge vocabulary.
const (
	ModePublic       = "public"
	ModeEmailDomain  = "email_domain"
	ModeEmailCapture = "email_capture"
	ModeInviteOnly   = "invite_only"
	ModeContract     = "contract"
	ModeReview       = "review"
	ModeKeys         = "keys"
	SyncLocal        = "local"
	SyncSynced       = "synced"
	SyncPending      = "pending"
	SyncOffline      = "offline"
	SyncConflict     = "conflict"
	// UseLocal and UseAccount choose which edit resolves a conflict.
	UseLocal   = "local"
	UseAccount = "account"
)

// Definition holds only future-publication policy, never recipient grants.
type Definition struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Mode           string   `json:"mode"`
	EmailDomain    string   `json:"email_domain,omitempty"`
	AllowedEmails  []string `json:"allowed_emails,omitempty"`
	ContractID     string   `json:"contract_id,omitempty"`
	RequirePasskey *bool    `json:"require_passkey,omitempty"`
	// Share-time settings. Pointers keep an explicit default (false), so
	// a library written back holds exactly what was read.
	// LinkLimits applies to the links a public rule shares; nil shares the
	// resource's permanent address.
	LinkLimits *LinkLimits `json:"link_limits,omitempty"`
	// ApprovalExpiresIn is how long a review or keys approval lasts; nil
	// approvals never expire. It travels in the policy and the service enforces it.
	ApprovalExpiresIn *string `json:"approval_expires_in,omitempty"`
	// Payment makes a contract rule "People who pay". It holds no Stripe
	// account: the connected one is read when the rule is applied.
	Payment *Payment `json:"payment,omitempty"`
	// raw is the rule exactly as read when it holds fields this CLI does not
	// model (qurl.AccessRule.HasUnknownFields), such as ones a newer service
	// adds. Such a rule is listed, deleted and written back as raw, never
	// edited or applied: dropping a setting could share more openly.
	raw json.RawMessage
}

// HasUnknownFields reports whether the rule holds fields this CLI does not model.
func (d *Definition) HasUnknownFields() bool { return d.raw != nil }

// MarshalJSON writes a rule with unknown fields exactly as it was read.
func (d Definition) MarshalJSON() ([]byte, error) { //nolint:gocritic // A value receiver marshals every copy, so none drops its unknown fields.
	type plain Definition
	if d.raw == nil {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		err := enc.Encode(plain(d))
		return out.Bytes(), err
	}
	var read Definition
	if json.Unmarshal(d.raw, &read) != nil || !EqualItems([]Definition{read}, []Definition{d}) {
		return nil, ErrNewerRule
	}
	return d.raw, nil
}

// Payment is a CRID payment policy without its account; the SDK's policy
// validation checks it.
type Payment struct {
	PriceID       string `json:"price_id"`
	AccessSeconds int64  `json:"access_seconds"`
}

// validationAccount stands in for the account a paid rule never stores, so
// the SDK checks the rest of its payment.
const validationAccount = "acct_rule"

// LinkLimits bounds one minted temporary link. Durations use the service's
// expires_in and session_duration grammar; nil one_time_use is false.
type LinkLimits struct {
	// Share command overrides are never persisted as part of an access rule.
	Window          *AccessWindow `json:"-"`
	ExpiresIn       string        `json:"expires_in"`
	OneTimeUse      *bool         `json:"one_time_use,omitempty"`
	SessionDuration *string       `json:"session_duration,omitempty"`
}

// AccessWindow is a per-link override from the share command.
type AccessWindow struct {
	Start time.Time
	End   time.Time
}

// Bounds is an inclusive duration range.
type Bounds struct{ Min, Max time.Duration }

const day = 24 * time.Hour

// TODO(upstream-contract): bounds copied from the frozen access-rule contract
// and CreateQurlRequest; keep identical to qurl-service.
var (
	LinkExpiry     = Bounds{time.Minute, 30 * day}
	SessionLength  = Bounds{time.Second, day}
	ApprovalExpiry = Bounds{time.Hour, 365 * day}
)

// Parse reads s in the service duration grammar and reports whether it is in range.
func (b Bounds) Parse(s string) (time.Duration, bool) {
	d, err := ParseDuration(s)
	return d, err == nil && d >= b.Min && d <= b.Max
}

// ParseDuration is Go's duration grammar plus whole days ("7d") and weeks ("1w").
// TODO(upstream-contract): copied from qurl-service internal/domain/duration.go
// ParseDuration; keep identical.
func ParseDuration(s string) (time.Duration, error) {
	if len(s) < 2 {
		return 0, fmt.Errorf("invalid duration: %s", s)
	}
	unit, value := s[len(s)-1:], s[:len(s)-1]
	n, err := strconv.Atoi(value)
	if err != nil {
		return time.ParseDuration(s)
	}
	if n < 0 {
		return 0, errors.New("invalid duration: negative value not allowed")
	}
	// Local guard (qurl-service#2054 adds it upstream): a huge day or week
	// count would overflow into range. Other units go to time.ParseDuration.
	switch unit {
	case "d", "w":
		size := day
		if unit == "w" {
			size = 7 * day
		}
		if n > int(math.MaxInt64/int64(size)) {
			return 0, fmt.Errorf("invalid duration: %s", s)
		}
		return time.Duration(n) * size, nil
	default:
		return time.ParseDuration(s)
	}
}

// Validate checks the limits against the service's link bounds.
func (l LinkLimits) Validate() error {
	if _, ok := LinkExpiry.Parse(l.ExpiresIn); !ok {
		return errors.New("link_limits.expires_in must be from 1m to 30d")
	}
	if l.SessionDuration != nil && !ValidSessionLength(*l.SessionDuration) {
		return errors.New("link_limits.session_duration must be whole seconds from 1s to 24h")
	}
	return nil
}

// ValidateNewExpiry checks the link expiry on a new or edited rule. Existing
// service rules can have fractions, which the mint path rounds down.
func (l LinkLimits) ValidateNewExpiry() error {
	d, ok := LinkExpiry.Parse(l.ExpiresIn)
	if !ok || len(l.ExpiresIn) > 16 || d%time.Second != 0 {
		return errors.New("--expires-in must be from 1m to 30d in whole seconds, such as 1h or 7d")
	}
	return nil
}

func (d *Definition) validateSettings() error {
	if d.RequirePasskey != nil && !EmailAccess(d.Mode) {
		return errors.New("require_passkey applies only to email access rules")
	}
	if l := d.LinkLimits; l != nil {
		if d.Mode != ModePublic {
			return errors.New("link limits apply only to public rules")
		}
		if err := l.Validate(); err != nil {
			return err
		}
	}
	if d.ApprovalExpiresIn != nil {
		if !ApprovalsApply(d.Mode) {
			return errors.New("approval_expires_in applies only to review and keys rules")
		}
		if _, ok := ApprovalExpiry.Parse(*d.ApprovalExpiresIn); !ok {
			return errors.New("approval_expires_in must be from 1h to 365d")
		}
	}
	// The SDK checks the price and duration; public rules never reach it.
	if d.Payment != nil && d.Mode != ModeContract {
		return errors.New("payment applies only to contract rules")
	}
	return nil
}

// ApprovalsApply reports whether a rule of mode has approvals that can expire.
func ApprovalsApply(mode string) bool { return mode == ModeReview || mode == ModeKeys }

// ValidSessionLength reports whether s is a session_duration the service
// accepts: whole seconds, because that is its wire unit.
func ValidSessionLength(s string) bool {
	d, ok := SessionLength.Parse(s)
	return ok && d%time.Second == 0
}

func (d *Definition) hasSettings() bool {
	return d.LinkLimits != nil || d.ApprovalExpiresIn != nil || d.RequirePasskey != nil
}

func samePointer[T comparable](a, b *T) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// sameSettings compares field presence too, since an explicit default round-trips.
func sameSettings(a, b *Definition) bool {
	return sameLinkLimits(a.LinkLimits, b.LinkLimits) && samePointer(a.ApprovalExpiresIn, b.ApprovalExpiresIn) && samePointer(a.RequirePasskey, b.RequirePasskey)
}

// SameEffectiveLinkLimits compares what the limits do: durations by length
// ("60m" is "1h"), and an explicit one_time_use false is the same as omitting
// it. session_duration has no such default, since omitting it leaves the
// client's own.
func SameEffectiveLinkLimits(a, b *LinkLimits) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameDuration(&a.ExpiresIn, &b.ExpiresIn) && sameDuration(a.SessionDuration, b.SessionDuration) &&
		(a.OneTimeUse != nil && *a.OneTimeUse) == (b.OneTimeUse != nil && *b.OneTimeUse)
}

// sameDuration compares presence, then length; unparsable values compare as text.
func sameDuration(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, errA := ParseDuration(*a)
	y, errB := ParseDuration(*b)
	if errA != nil || errB != nil {
		return *a == *b
	}
	return x == y
}

// sameLinkLimits compares limits field by field, presence included.
func sameLinkLimits(a, b *LinkLimits) bool {
	return a == b || a != nil && b != nil && a.ExpiresIn == b.ExpiresIn && samePointer(a.OneTimeUse, b.OneTimeUse) && samePointer(a.SessionDuration, b.SessionDuration)
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Modes is the exact creation vocabulary this binary can enforce.
func Modes() []string {
	return []string{ModePublic, ModeKeys, ModeInviteOnly, ModeEmailCapture, ModeEmailDomain, ModeReview, ModeContract}
}

// BuiltIns returns independent immutable ready-made choices.
func BuiltIns() []Definition {
	return []Definition{
		{ID: "builtin.public", Name: "Anyone with the link", Mode: ModePublic},
		{ID: "builtin.invite_only", Name: "People you invite", Mode: ModeInviteOnly},
		{ID: "builtin.review", Name: "People you approve", Mode: "review"},
		{ID: "builtin.email_capture", Name: "Anyone with a verified email", Mode: ModeEmailCapture},
		{ID: "builtin.keys", Name: "Devices you approve", Mode: "keys"},
	}
}

// OnlyFirstPersonID selects the One-time link preset wherever a rule is chosen.
const OnlyFirstPersonID = "once"

// IsPresetID reports whether id names a ready-made choice: a built-in or the
// One-time link preset. Saved rules never carry one.
func IsPresetID(id string) bool {
	return strings.HasPrefix(id, BuiltInPrefix) || id == OnlyFirstPersonID
}

// BuiltInPrefix marks the catalog's built-in rule IDs, such as builtin.review.
const BuiltInPrefix = "builtin."

// OnlyFirstPersonLabel is the preset's name on every surface.
const OnlyFirstPersonLabel = "One-time link"

// OnlyFirstPerson is Anyone with the link on a single-use link that expires
// like any temporary link. It is a preset, never saved as a rule; it matches
// the catalog's defaults entry, which TestFrozenCatalogContract enforces.
func OnlyFirstPerson() Definition {
	return Definition{ID: OnlyFirstPersonID, Name: OnlyFirstPersonLabel, Mode: ModePublic, LinkLimits: &LinkLimits{ExpiresIn: "30d", OneTimeUse: new(true), SessionDuration: new("24h")}}
}

// Policy expands this preset into an independent resource policy snapshot.
// A paid rule's payment has no account, so the policy fails validation until
// the connected account is filled in.
func (d *Definition) Policy(version int64) qurl.ConsumerAccessPolicy {
	policy := qurl.ConsumerAccessPolicy{Mode: d.Mode, Version: version, ContractID: d.ContractID, EmailDomain: d.EmailDomain, AllowedEmails: slices.Clone(d.AllowedEmails), ApprovalExpiresIn: d.approvalExpiresIn()}
	if d.RequirePasskey != nil {
		policy.RequirePasskey = *d.RequirePasskey
	}
	if d.Payment != nil {
		policy.Payment = &qurl.CRIDPaymentPolicy{PriceID: d.Payment.PriceID, AccessSeconds: d.Payment.AccessSeconds}
	}
	return policy
}

// EmailAccess reports whether a policy verifies a mailbox.
func EmailAccess(mode string) bool {
	return mode == ModeEmailCapture || mode == ModeEmailDomain || mode == ModeInviteOnly || mode == ModeReview
}

func (d *Definition) approvalExpiresIn() string {
	if d.ApprovalExpiresIn == nil {
		return ""
	}
	return *d.ApprovalExpiresIn
}

// Validate rejects unsupported modes and contradictory or malformed definitions.
// A built-in matches by ID and policy only, so its display name may change.
func (d *Definition) Validate(builtin bool) error {
	if builtin {
		if !validName(d.Name) || !d.builtIn() {
			return errors.New("unsupported built-in access rule")
		}
		return nil
	}
	if err := d.validateSettings(); err != nil {
		return err
	}
	if !uuidPattern.MatchString(d.ID) || !validName(d.Name) {
		return errors.New("invalid access rule identity or name")
	}
	if d.Mode == ModePublic {
		if d.EmailDomain != "" || len(d.AllowedEmails) > 0 || d.ContractID != "" {
			return errors.New("public access rule cannot contain private settings")
		}
		return nil
	}
	policy := d.Policy(1)
	if policy.Payment != nil {
		policy.Payment.AccountID = validationAccount
	}
	if policy.Validate() != nil {
		return errors.New("invalid access rule policy")
	}
	return nil
}

// maxStackedMarks is the most combining marks one base character may carry.
const maxStackedMarks = 3

// validName accepts 1-120 runes of single-line display text.
// TODO(upstream-contract): copied from qurl-service internal/domain/access_rule_name.go
// validAccessRuleName; keep identical, since a stricter copy fails sync on read.
func validName(name string) bool {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 120 || strings.TrimSpace(name) == "" {
		return false
	}
	runes := []rune(name)
	marks, base := 0, false
	for i, c := range runes {
		// Emoji ZWJ, tag sequences and in-word script joiners are the only format characters allowed.
		if unicode.Is(unicode.Cf, c) && emojiFormatRune(runes, i) {
			continue
		}
		if unicode.IsControl(c) || unicode.In(c, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
		// Combining marks need a base and stack at most maxStackedMarks deep.
		switch {
		case unicode.In(c, unicode.M):
			marks++
			if !base || marks > maxStackedMarks {
				return false
			}
		case unicode.IsSpace(c):
			marks, base = 0, false
		default:
			marks, base = 0, true
		}
	}
	return true
}

const cancelTag = '\U000E007F'

func tagSpec(r rune) bool { return r >= '\U000E0020' && r < cancelTag }

// emojiFormatRune accepts a zero width joiner between two emoji (after any
// skin-tone modifier or variation selector), a script joiner, and the tag
// characters of a subdivision flag.
func emojiFormatRune(runes []rune, i int) bool {
	if c := runes[i]; c == cancelTag || tagSpec(c) {
		return subdivisionFlagTag(runes, i)
	}
	if scriptJoiner(runes, i) {
		return true
	}
	if runes[i] != '\u200d' || i == 0 || i+1 == len(runes) || !unicode.Is(unicode.So, runes[i+1]) {
		return false
	}
	prev := i - 1
	if runes[prev] == '\ufe0f' && prev > 0 {
		prev--
	}
	if runes[prev] >= '\U0001F3FB' && runes[prev] <= '\U0001F3FF' && prev > 0 {
		prev-- // skin-tone modifier
	}
	return unicode.Is(unicode.So, runes[prev])
}

// joinerScripts are the scripts whose words use the zero width (non-)joiner.
var joinerScripts = []*unicode.RangeTable{unicode.Arabic, unicode.Syriac, unicode.Devanagari, unicode.Bengali,
	unicode.Gurmukhi, unicode.Gujarati, unicode.Oriya, unicode.Tamil, unicode.Telugu, unicode.Kannada,
	unicode.Malayalam, unicode.Sinhala}

// scriptJoiner accepts a ZWNJ or ZWJ between a letter or mark and a letter of one joiner script.
func scriptJoiner(runes []rune, i int) bool {
	if (runes[i] != '\u200c' && runes[i] != '\u200d') || i == 0 || i+1 == len(runes) {
		return false
	}
	prev, next := runes[i-1], runes[i+1]
	if !unicode.IsLetter(prev) && !unicode.In(prev, unicode.M) || !unicode.IsLetter(next) {
		return false
	}
	return slices.ContainsFunc(joinerScripts, func(script *unicode.RangeTable) bool {
		return unicode.Is(script, prev) && unicode.Is(script, next)
	})
}

// subdivisionFlagTag accepts a tag in the black flag, one to six tag specs, then the cancel tag.
func subdivisionFlagTag(runes []rune, i int) bool {
	first, end := i, i
	for first > 0 && tagSpec(runes[first-1]) {
		first--
	}
	for end < len(runes) && tagSpec(runes[end]) {
		end++
	}
	specs := end - first
	return first > 0 && runes[first-1] == '\U0001F3F4' && specs >= 1 && specs <= 6 && end < len(runes) && runes[end] == cancelTag
}

func (d *Definition) builtIn() bool {
	// The One-time link preset is the one ready-made choice with link limits.
	if once := OnlyFirstPerson(); d.ID == once.ID {
		return d.Mode == once.Mode && d.Policy(1).SameDefinition(once.Policy(1)) && d.ApprovalExpiresIn == nil && SameEffectiveLinkLimits(d.LinkLimits, once.LinkLimits)
	}
	builtIns := BuiltIns()
	for i := range builtIns {
		if b := &builtIns[i]; b.ID == d.ID && b.Policy(1).SameDefinition(d.Policy(1)) && !d.hasSettings() {
			return true
		}
	}
	return false
}

// ValidateItems checks a complete custom library, returning ErrLibraryLimit
// when only the count or size budget is exceeded.
func ValidateItems(items []Definition) error {
	if items == nil {
		return errors.New("access rules require an array")
	}
	seen := map[string]bool{}
	// TODO(upstream-contract): copied from qurl-service
	// internal/repository/access_rules.go ValidateAccessRules; keep identical.
	size := 8192
	for i := range items {
		d := &items[i]
		if d.Validate(false) != nil || seen[d.ID] {
			return errors.New("invalid or duplicate custom access rule")
		}
		seen[d.ID] = true
		size += 7 + len("idnamemode") + len(d.ID) + len(d.Name) + len(d.Mode)
		if d.EmailDomain != "" {
			size += len(fieldEmailDomain) + len(d.EmailDomain)
		}
		if d.ContractID != "" {
			size += len("contract_id") + len(d.ContractID)
		}
		if d.AllowedEmails != nil {
			size += 3 + len("allowed_emails")
			for _, e := range d.AllowedEmails {
				size += 1 + len(e)
			}
		}
		size += settingsSize(d)
	}
	if len(items) > MaxItems || size > MaxBytes {
		return ErrLibraryLimit
	}
	return nil
}

// settingsSize counts field names and values; a boolean is 1 byte.
// TODO(upstream-contract): copied from qurl-service
// internal/repository/access_rules.go accessRuleSettingsSize; keep identical.
func settingsSize(d *Definition) int {
	size := 0
	if d.RequirePasskey != nil {
		size += len("require_passkey") + 1
	}
	if d.ApprovalExpiresIn != nil {
		size += len("approval_expires_in") + len(*d.ApprovalExpiresIn)
	}
	if l := d.LinkLimits; l != nil {
		size += 3 + len("link_limits") + len("expires_in") + len(l.ExpiresIn)
		if l.OneTimeUse != nil {
			size += len("one_time_use") + 1
		}
		if l.SessionDuration != nil {
			size += len("session_duration") + len(*l.SessionDuration)
		}
	}
	if p := d.Payment; p != nil {
		size += 3 + len("payment") + len("price_id") + len(p.PriceID) + len("access_seconds") + len(strconv.FormatInt(p.AccessSeconds, 10))
	}
	return size
}

// Find returns the one rule whose ID or exact name is selector. Names match
// exactly here; NameTaken ignores case so no two names differ only by case.
func Find(selector string, lists ...[]Definition) (Definition, error) {
	var matches []Definition
	for _, list := range lists {
		for i := range list {
			d := &list[i]
			if d.ID == selector {
				return *d, nil
			}
			if d.Name == selector && !slices.ContainsFunc(matches, func(m Definition) bool { return m.ID == d.ID }) {
				matches = append(matches, *d)
			}
		}
	}
	switch len(matches) {
	case 0:
		return Definition{}, ErrRuleNotFound
	case 1:
		return matches[0], nil
	default:
		return Definition{}, ErrAmbiguousRule
	}
}

// NameTaken reports whether another custom rule, a built-in or the One-time
// link preset already uses d's name, ignoring case and surrounding space.
func NameTaken(items []Definition, d *Definition) bool {
	name := strings.TrimSpace(d.Name)
	// --rule reads these selectors as presets before saved names, so a rule named
	// "once" or "builtin.…" could never be chosen and would silently pick a preset.
	if strings.EqualFold(name, OnlyFirstPersonID) || strings.HasPrefix(strings.ToLower(name), BuiltInPrefix) {
		return true
	}
	return slices.ContainsFunc(append(append(BuiltIns(), OnlyFirstPerson()), items...), func(other Definition) bool {
		return other.ID != d.ID && strings.EqualFold(strings.TrimSpace(other.Name), name)
	})
}

// Merge preserves local edits while accepting independent remote changes.
// Conflicting edits/deletions retain the local choice until explicit resolution.
func Merge(base, local, remote []Definition) (items []Definition, conflicts []string) {
	index := func(items []Definition) map[string]Definition {
		result := map[string]Definition{}
		for i := range items {
			result[items[i].ID] = items[i]
		}
		return result
	}
	b, l, r := index(base), index(local), index(remote)
	result := make([]Definition, 0, len(local)+len(remote))
	conflicts = []string{}
	ids, seen := []string{}, map[string]bool{}
	for _, side := range [][]Definition{remote, local, base} {
		for i := range side {
			if !seen[side[i].ID] {
				seen[side[i].ID] = true
				ids = append(ids, side[i].ID)
			}
		}
	}
	for _, id := range ids {
		before, bok := b[id]
		here, lok := l[id]
		there, rok := r[id]
		localChanged := bok != lok || !EqualItems([]Definition{before}, []Definition{here})
		remoteChanged := bok != rok || !EqualItems([]Definition{before}, []Definition{there})
		selected, exists := there, rok
		if localChanged {
			selected, exists = here, lok
			if remoteChanged && (lok != rok || !EqualItems([]Definition{here}, []Definition{there})) {
				conflicts = append(conflicts, id)
			}
		}
		if exists {
			result = append(result, selected)
		}
	}
	return result, conflicts
}

// Local revision and account guards never carry rule contents.
var (
	ErrConflict        = errors.New("access rules changed; reload before retrying")
	ErrRuleConflict    = fmt.Errorf("%w: resolve this rule's sync conflict first", ErrConflict)
	ErrAccountMismatch = errors.New("access rules belong to another account or deployment; use that profile")
	ErrUnlinked        = errors.New("access rules are local until this device is linked to an account")
	ErrRuleNotFound    = errors.New("access rule not found")
	ErrAmbiguousRule   = errors.New("more than one access rule has this name; use its ID")
	ErrDuplicateName   = errors.New("an access rule with this name already exists")
	ErrLibraryLimit    = errors.New("access rules exceed the 100-rule or size limit")
	ErrNewerRule       = errors.New("access rule has settings from a newer qURL app and cannot be changed or used here")
)

// AccountLibrary is the authenticated service snapshot, never printed directly.
// The service's built-ins are ignored: the CLI never uses them.
type AccountLibrary struct {
	AccountID string       `json:"account_id"`
	Version   int64        `json:"version"`
	Items     []Definition `json:"items"`
}

// Remote preserves the library's whole-list CAS contract.
type Remote interface {
	Load(context.Context) (AccountLibrary, error)
	Replace(context.Context, int64, []Definition) (AccountLibrary, error)
}

// Snapshot is the stable CLI/Desktop result; account identity stays internal.
type Snapshot struct {
	SchemaVersion int          `json:"schema_version"`
	LocalVersion  int64        `json:"local_version"`
	Items         []Definition `json:"items"`
	BuiltIns      []Definition `json:"built_ins"`
	Sync          string       `json:"sync"`
	Conflicts     []string     `json:"conflicts"`
}

// EqualItems compares policy definitions in library order.
func EqualItems(a, b []Definition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Name != b[i].Name || !a[i].Policy(1).Equal(b[i].Policy(1)) || !sameSettings(&a[i], &b[i]) || !sameJSON(a[i].raw, b[i].raw) {
			return false
		}
	}
	return true
}

// sameJSON compares two optional JSON values ignoring member order and spacing.
func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	decode := func(raw json.RawMessage) (any, error) {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber() // large integers stay exact
		err := decoder.Decode(&value)
		return value, err
	}
	x, errX := decode(a)
	y, errY := decode(b)
	return a != nil && b != nil && errX == nil && errY == nil && reflect.DeepEqual(x, y)
}

// Validate verifies a complete service response without guessing absent fields.
func (l AccountLibrary) Validate() error {
	if strings.TrimSpace(l.AccountID) == "" || l.Version < 0 || l.Version > MaxVersion || ValidateItems(l.Items) != nil {
		return errors.New("invalid account access rules response")
	}
	return nil
}

// UnmarshalJSON preserves field presence so irrelevant empty settings cannot pass.
// Fields the SDK does not model are kept in raw, so a write-back never drops one.
func (d *Definition) UnmarshalJSON(data []byte) error {
	type plain Definition
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields["id"] == nil || fields["name"] == nil || fields["mode"] == nil {
		return errors.New("invalid access rule definition")
	}
	var parsed plain
	var err error
	if json.Unmarshal(data, &parsed) != nil {
		return errors.New("invalid access rule definition")
	}
	if parsed.raw, err = unknownFieldsRaw(data); err != nil {
		return err
	}
	for key, value := range fields {
		switch key {
		case "id", "name", "mode":
		case "contract_id":
			if parsed.Mode != "contract" || bytes.Equal(value, []byte("null")) {
				return errors.New("invalid access rule definition")
			}
		case fieldEmailDomain, "allowed_emails":
			if parsed.Mode != ModeEmailDomain || bytes.Equal(value, []byte("null")) {
				return errors.New("invalid access rule definition")
			}
		case "link_limits", "payment":
			// A nested null or missing member would read as omitted or zero;
			// Validate checks the mode.
			if !presentWithoutNulls(value, requiredMembers[key]...) {
				return errors.New("invalid access rule definition")
			}
		case "require_passkey", "approval_expires_in":
			if bytes.Equal(value, []byte("null")) {
				return errors.New("invalid access rule definition")
			}
		}
	}
	*d = Definition(parsed)
	return nil
}

// unknownFieldsRaw returns data compacted when it holds a field the SDK does
// not model, or nil when it holds none.
func unknownFieldsRaw(data []byte) (json.RawMessage, error) {
	var probe qurl.AccessRule
	var compact bytes.Buffer
	if json.Unmarshal(data, &probe) != nil || json.Compact(&compact, data) != nil {
		return nil, errors.New("invalid access rule definition")
	}
	if !probe.HasUnknownFields() {
		return nil, nil
	}
	return compact.Bytes(), nil
}

// requiredMembers are the members each nested setting must hold.
var requiredMembers = map[string][]string{"link_limits": {"expires_in"}, "payment": {"price_id", "access_seconds"}}

// presentWithoutNulls reports whether value is an object holding every required and no null member.
func presentWithoutNulls(value json.RawMessage, required ...string) bool {
	var members map[string]json.RawMessage
	if json.Unmarshal(value, &members) != nil || members == nil {
		return false
	}
	for _, name := range required {
		if members[name] == nil {
			return false
		}
	}
	for _, member := range members {
		if bytes.Equal(member, []byte("null")) {
			return false
		}
	}
	return true
}

// SameItem includes the absence of a UUID when comparing conflict choices.
func SameItem(a, b []Definition, id string) bool {
	first := slices.IndexFunc(a, func(d Definition) bool { return d.ID == id })
	second := slices.IndexFunc(b, func(d Definition) bool { return d.ID == id })
	if first < 0 || second < 0 {
		return first == second
	}
	return EqualItems(a[first:first+1], b[second:second+1])
}
