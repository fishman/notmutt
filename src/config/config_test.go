// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/fishman/notmutt/lib/tui/keymap"

	"notmutt/core"
)

func write(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestDeriveAccountViews pins the per-account view derivation (R1:
// virtual views are tag queries; the muttrc folder:/^<folder>\//
// account-tag pattern as data). Every account - read-only included, a
// view is a query, never a write (R2's rules govern writes only) -
// owns a view over its account tag, numbered by sorted account name in
// the vim index scheme (g1..gN), and the account tag respects the
// folder override.
func TestDeriveAccountViews(t *testing.T) {
	dir := write(t, "")
	os.WriteFile(filepath.Join(dir, "accounts.toml"), []byte(`
[accounts.acme]
from = "Ann <ann@example.com>"
folder = "acme-folder"

[accounts.atlas]
from = "Ann <ann@atlas.example.com>"

[accounts.gmail]
from = "Ann <ann@gmail.example.com>"

[accounts.toptal]
from = "Ann <ann@toptal.example.com>"
readonly = true
`), 0600)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"acme-folder", "atlas", "gmail", "toptal"} {
		v, ok := cfg.Views[tag]
		if !ok {
			t.Fatalf("view %q not derived", tag)
		}
		if v.Query != "tag:"+tag {
			t.Fatalf("view %q query = %q", tag, v.Query)
		}
	}
	if _, ok := cfg.Views["acme"]; ok {
		t.Fatal("view must use the account folder, not the account name")
	}
	// g1..gN by sorted account name: acme-folder, atlas, gmail, toptal
	for n, tag := range []string{"acme-folder", "atlas", "gmail", "toptal"} {
		if act := cfg.Bindings["index"][fmt.Sprintf("g %d", n+1)]; act != "goto-"+tag {
			t.Fatalf("g %d = %q, want goto-%s", n+1, act, tag)
		}
	}
	if cfg.ActiveView != "inbox" {
		t.Fatalf("active view = %q", cfg.ActiveView)
	}
}

// TestDeriveAccountViewsUserOverride pins the precedence: a [view]
// entry with the account's tag wins over the derivation, and a key the
// user already bound is never replaced. Derivation is idempotent - the
// second Load sees the merged accounts and no-op's on existing entries.
func TestDeriveAccountViewsUserOverride(t *testing.T) {
	dir := write(t, "")
	os.WriteFile(filepath.Join(dir, "accounts.toml"), []byte(`
[accounts.gmail]
from = "Ann <ann@example.com>"

[view.gmail]
query = "tag:inbox"
`), 0600)
	os.WriteFile(filepath.Join(dir, "binds.toml"), []byte(`
[schemes.vim.index]
"g 1" = { fun = "cursor-top" }
`), 0600)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Views["gmail"].Query != "tag:inbox" {
		t.Fatalf("user view must win: %+v", cfg.Views["gmail"])
	}
	if cfg.Bindings["index"]["g 1"] != "cursor-top" {
		t.Fatalf("user key must win: %q", cfg.Bindings["index"]["g 1"])
	}
}

func TestLoadValid(t *testing.T) {
	cfg, err := Load(write(t, `
[ui]
keymap = "emacs"

[view.inbox]
query = "tag:inbox"
threads = true
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Keymap != "emacs" {
		t.Fatalf("keymap = %q", cfg.UI.Keymap)
	}
	if cfg.Views["inbox"].Query != "tag:inbox" || !cfg.Views["inbox"].Threads {
		t.Fatalf("view parse wrong: %+v", cfg.Views["inbox"])
	}
	// only inbox/archive thread by default; the rest are flat lists
	for name, flat := range map[string]bool{"inbox": false, "archive": false, "unread": true, "deleted": true, "pending": true, "sent": true, "spam": true, "draft": true} {
		if cfg.Views[name].Threads == flat {
			t.Fatalf("view %s threads = %v (want %v)", name, cfg.Views[name].Threads, !flat)
		}
	}
}

// TestLoadPagerThreadMarkStyles pins the pager thread-position styles:
// the [theme.dark.pager] recent/other-side keys decode, and a
// non-style value there is a load error.
func TestLoadPagerThreadMarkStyles(t *testing.T) {
	cfg, err := Load(write(t, `
[theme.dark.pager]
recent = { fg = "base0C" }
other-side = { fg = "base0E", attrs = ["bold"] }
`))
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Theme.Variants["dark"].Pager
	if p.Recent.Fg != "base0C" || p.OtherSide.Fg != "base0E" || !slices.Contains(p.OtherSide.Attrs, "bold") {
		t.Fatalf("pager mark styles wrong: %+v %+v", p.Recent, p.OtherSide)
	}
	if _, err := Load(write(t, `
[theme.dark.pager]
recent = "not a style"
`)); err == nil {
		t.Fatal("a non-style recent value must be a load error")
	}
}

// TestLoadMultipleFiles pins the multi-file merge: every *.toml in the
// dir loads, tables merge across files, config.toml wins on conflicts
// (the splits merge first, the main file last), keys absent from
// config.toml survive from the splits, and a single-file dir loads.
// TestLoadGlyphSet pins the [ui] glyph-set preset: utf-8 (the default,
// also for a config dir with no files) carries the box-drawing tree
// glyphs, "ascii" stays selectable, an explicit [ui.glyphs] tree key
// overrides the preset, and an unknown value is a load error.
func TestLoadGlyphSet(t *testing.T) {
	utf8 := func(g Glyphs) bool {
		return g.Tree == "▸ " && g.TreeChild == "│ " && g.TreeBranch == "├─" && g.TreeLeaf == "└─" && g.TreeLeafDesc == "┌─"
	}
	for name, dir := range map[string]string{"empty file": write(t, ""), "no files": t.TempDir()} {
		cfg, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.UI.GlyphSet != "utf-8" || !utf8(cfg.UI.Glyphs) {
			t.Fatalf("%s: utf-8 glyphs must be the default: %q %+v", name, cfg.UI.GlyphSet, cfg.UI.Glyphs)
		}
		if cfg.UI.Glyphs.Staged != "*" {
			t.Fatalf("glyph-set must not touch non-tree glyphs: %+v", cfg.UI.Glyphs)
		}
	}
	if d := Default(); d.UI.GlyphSet != "utf-8" || !utf8(d.UI.Glyphs) {
		t.Fatalf("Default() must carry the utf-8 preset: %q %+v", d.UI.GlyphSet, d.UI.Glyphs)
	}
	cfg, err := Load(write(t, "[ui]\nglyph-set = \"ascii\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Glyphs.Tree != "+ " || cfg.UI.Glyphs.TreeChild != "| " ||
		cfg.UI.Glyphs.TreeBranch != "|-" || cfg.UI.Glyphs.TreeLeaf != "`-" || cfg.UI.Glyphs.TreeLeafDesc != "/-" {
		t.Fatalf("ascii glyph-set must swap in the ASCII tree glyphs: %+v", cfg.UI.Glyphs)
	}
	cfg, err = Load(write(t, "[ui]\nglyph-set = \"utf-8\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Glyphs.Tree != "▸ " || cfg.UI.Glyphs.TreeChild != "│ " ||
		cfg.UI.Glyphs.TreeBranch != "├─" || cfg.UI.Glyphs.TreeLeaf != "└─" {
		t.Fatalf("utf-8 glyph-set must swap in the box-drawing tree glyphs: %+v", cfg.UI.Glyphs)
	}
	cfg, err = Load(write(t, "[ui]\nglyph-set = \"utf-8\"\n\n[ui.glyphs]\ntree = \"> \"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Glyphs.Tree != "> " || cfg.UI.Glyphs.TreeChild != "│ " {
		t.Fatalf("an explicit tree glyph must override the preset: %+v", cfg.UI.Glyphs)
	}
	if _, err := Load(write(t, "[ui]\nglyph-set = \"box\"\n")); err == nil {
		t.Fatal("an unknown glyph-set must be a load error")
	}
}

// TestDefaultThreadWindow pins the [index.thread] defaults: no window
// (max-rows 0) and newest-first, both overridable.
func TestDefaultThreadWindow(t *testing.T) {
	for name, load := range map[string]func() (Config, error){
		"Default":    func() (Config, error) { return Default(), nil },
		"empty file": func() (Config, error) { return Load(write(t, "")) },
		"no files":   func() (Config, error) { return Load(t.TempDir()) },
	} {
		c, err := load()
		if err != nil {
			t.Fatal(err)
		}
		if c.Index.Thread.MaxRows != 0 || c.Index.Thread.Sort != "desc" {
			t.Fatalf("%s: want no window, desc; got %+v", name, c.Index.Thread)
		}
	}
	c, err := Load(write(t, "[index.thread]\nmax-rows = 10\nsort = \"asc\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Index.Thread.MaxRows != 10 || c.Index.Thread.Sort != "asc" {
		t.Fatalf("explicit [index.thread] must override the defaults: %+v", c.Index.Thread)
	}
}

// TestSearchOpenValidation pins the [ui] search-open enum: "active"
// (the default) and "background" load, anything else is a load error
// (the strict-load pattern).
func TestSearchOpenValidation(t *testing.T) {
	if Default().UI.SearchOpen != "active" {
		t.Fatalf("default search-open must be active, got %q", Default().UI.SearchOpen)
	}
	for _, v := range []string{"active", "background"} {
		cfg, err := Load(write(t, "[ui]\nsearch-open = \""+v+"\"\n"))
		if err != nil {
			t.Fatalf("search-open %q must load: %v", v, err)
		}
		if cfg.UI.SearchOpen != v {
			t.Fatalf("search-open must round-trip %q, got %q", v, cfg.UI.SearchOpen)
		}
	}
	if _, err := Load(write(t, "[ui]\nsearch-open = \"auto\"\n")); err == nil {
		t.Fatal("an unknown search-open must be a load error")
	}
}

func TestLoadMultipleFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("accounts.toml", `
[accounts.gmail]
folder = "gmail"
preset = "gmail"
`)
	write("config.toml", `
[ui]
keymap = "emacs"

[notify]
max = 1
`)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Keymap != "emacs" || *cfg.Accounts["gmail"].Folder != "gmail" {
		t.Fatalf("cross-file merge wrong: %+v %+v", cfg.UI.Keymap, cfg.Accounts)
	}
	if cfg.Notify.Max != 1 {
		t.Fatalf("notify.max = %d", cfg.Notify.Max)
	}
	// a split's scalar conflicts with config.toml: config.toml wins
	// (it merges last); a key absent from config.toml survives from
	// the split
	write("filters.toml", `
[notify]
max = 4

[ui.tags]
max = 2
`)
	cfg, err = Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.Max != 1 {
		t.Fatalf("config.toml must win the conflict: notify.max = %d", cfg.Notify.Max)
	}
	if cfg.UI.Tags.Max != 2 {
		t.Fatalf("split-only keys must survive: ui.tags.max = %d", cfg.UI.Tags.Max)
	}
	if *cfg.Accounts["gmail"].Folder != "gmail" {
		t.Fatalf("split-only account keys must survive: %+v", cfg.Accounts)
	}
}

// TestLoadUnknownKeyNamesFile pins strict-load attribution: an unknown
// key errors naming the file that carries it.
func TestLoadUnknownKeyNamesFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "accounts.toml"), []byte("[notify]\nnonesuch = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), "accounts.toml") || !strings.Contains(err.Error(), "nonesuch") {
		t.Fatalf("want accounts.toml naming nonesuch, got %v", err)
	}
}

func TestLoadLuaNetworkStrictUnknownKey(t *testing.T) {
	// a typo inside [lua.network.<plugin>] must be a load error, not a
	// silently dead allowlist (a dead allowlist would DENY everything -
	// safe, but the typo would be invisible; a dead empty section would
	// be the opposite regression)
	_, err := Load(write(t, `
[lua.network.hubspot]
targts = ["api.hubspot.com"]
`))
	if err == nil || !strings.Contains(err.Error(), "targts") {
		t.Fatalf("unknown [lua.network] key must be a load error naming it, got: %v", err)
	}
}

func TestLoadLuaNetworkSection(t *testing.T) {
	cfg, err := Load(write(t, `
[lua.network.hubspot]
targets = ["api.hubspot.com", "*.hubspot.com"]
paths = ["GET /crm/v3/objects/contacts*", "post /crm/v3/objects/contacts"]
`))
	if err != nil {
		t.Fatal(err)
	}
	r, ok := cfg.Lua.Network["hubspot"]
	if !ok || len(r.Targets) != 2 || len(r.Paths) != 2 {
		t.Fatalf("lua.network = %+v", cfg.Lua.Network)
	}
}

func TestLoadLuaNetworkPathRuleMalformed(t *testing.T) {
	// a paths entry is "METHOD /path" - anything else is a config error,
	// not a silently dead rule (a dead rule denies safely, but the typo
	// would be invisible)
	for _, entry := range []string{"GET", " /crm", "GETcrm", "GET ", "GET  /x"} {
		_, err := Load(write(t, `
[lua.network.hubspot]
targets = ["api.hubspot.com"]
paths = ["`+entry+`"]
`))
		if err == nil || !strings.Contains(err.Error(), "lua.network.hubspot.paths") {
			t.Fatalf("paths = %q must be a load error naming the section, got: %v", entry, err)
		}
	}
}

func TestLoadAttachCommands(t *testing.T) {
	cfg, err := Load(write(t, `
[attach-commands]
yazi = ["yazi", "--chooser-file"]
fzf = ["fzf", "--multi"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.AttachCommands) != 2 || len(cfg.AttachCommands["yazi"]) != 2 || cfg.AttachCommands["yazi"][1] != "--chooser-file" {
		t.Fatalf("attach-commands = %+v", cfg.AttachCommands)
	}
}

func TestLoadAttachCommandsEmptyArgvErrors(t *testing.T) {
	_, err := Load(write(t, `
[attach-commands]
yazi = []
`))
	if err == nil || !strings.Contains(err.Error(), "yazi") {
		t.Fatalf("empty argv must error naming the command, got: %v", err)
	}
}

// TestLoadAIProviders pins the [ai.<name>] section (R8): type is the
// protocol enum (the four vendors), pass_cmd is a tokenized argv (F4 -
// each element one argv word, never a shell string), zero
// max-tokens/timeout keep the call-site defaults.
func TestLoadAIProviders(t *testing.T) {
	cfg, err := Load(write(t, `
[ai.claude]
type = "anthropic"
model = "claude-sonnet-4-5"
pass_cmd = ["gpg", "-q", "-d", "/home/alpha/.ai/key.gpg"]

[ai.local]
type = "openai"
model = "qwen3:8b"
base-url = "http://localhost:11434/v1"

[ai.ds]
type = "deepseek"
model = "deepseek-v4-flash"

[ai.router]
type = "openrouter"
model = "anthropic/claude-sonnet-4-5"
`))
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.AI["claude"]
	if c.Type != "anthropic" || c.Model != "claude-sonnet-4-5" {
		t.Fatalf("claude = %+v", c)
	}
	if len(c.PassCmd) != 4 || c.PassCmd[3] != "/home/alpha/.ai/key.gpg" {
		t.Fatalf("claude pass_cmd = %v", c.PassCmd)
	}
	if cfg.AI["local"].BaseURL != "http://localhost:11434/v1" {
		t.Fatalf("local = %+v", cfg.AI["local"])
	}
	if cfg.AI["ds"].Type != "deepseek" || cfg.AI["router"].Type != "openrouter" {
		t.Fatalf("deepseek/openrouter = %+v / %+v", cfg.AI["ds"], cfg.AI["router"])
	}
}

func TestAIDataGrantResolution(t *testing.T) {
	cfg, err := Load(write(t, `
[ai-data.gmail]
data = ["participants", "subjects"]

[ai-data."*"]
data = ["count"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if allowed, ok := cfg.AIDataGrant("gmail"); !ok || !slices.Equal(allowed, []string{"participants", "subjects"}) {
		t.Fatalf("gmail = %v, %v", allowed, ok)
	}
	// explicit account wins over the "*" account
	if allowed, ok := cfg.AIDataGrant("gmail"); ok && slices.Equal(allowed, []string{"count"}) {
		t.Fatal("wildcard account must not beat the explicit account")
	}
	if allowed, ok := cfg.AIDataGrant("outlook"); !ok || !slices.Equal(allowed, []string{"count"}) {
		t.Fatalf("unlisted account = %v, %v (want the \"*\" fallback)", allowed, ok)
	}
	if _, ok := cfg.AIDataGrant(""); ok {
		t.Fatal("empty account must deny")
	}
}

func TestAIDataGrantDenyByDefault(t *testing.T) {
	cfg, err := Load(write(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.AIDataGrant("gmail"); ok {
		t.Fatal("no [ai-data] section must deny every account")
	}
}

func TestAIDataGrantWildcardField(t *testing.T) {
	cfg, err := Load(write(t, "[ai-data.gmail]\ndata = [\"*\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Collect(maps.Keys(AIDataFields))
	sort.Strings(want)
	allowed, ok := cfg.AIDataGrant("gmail")
	if !ok || !slices.Equal(allowed, want) {
		t.Fatalf("wildcard field = %v, %v; want every AIDataFields", allowed, ok)
	}
}

func TestLoadAIDataUnknownFieldErrors(t *testing.T) {
	_, err := Load(write(t, "[ai-data.gmail]\ndata = [\"subjects\", \"headers\"]\n"))
	if err == nil || !strings.Contains(err.Error(), "ai-data.gmail") {
		t.Fatalf("unknown field must be a load error, got: %v", err)
	}
}

// TestLoadComposeWrapWidth pins the [compose] wrap-width section: the
// default is mutt's 72, a user value loads.
func TestLoadComposeWrapWidth(t *testing.T) {
	if got := Default().Compose.WrapWidth; got != 72 {
		t.Fatalf("default wrap-width = %d, want 72", got)
	}
	cfg, err := Load(write(t, "[compose]\nwrap-width = 100\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Compose.WrapWidth != 100 {
		t.Fatalf("wrap-width = %d, want 100", cfg.Compose.WrapWidth)
	}
}

// TestLoadComposeForward pins the [compose] forward switch: the seed and
// the Go default are inline, a user value loads, an unknown shape errors.
func TestLoadComposeForward(t *testing.T) {
	if got := Default().Compose.Forward; got != "inline" {
		t.Fatalf("default forward = %q, want the seed's inline", got)
	}
	cfg, err := Load(write(t, "[compose]\nforward = \"attachment\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Compose.Forward != "attachment" {
		t.Fatalf("forward = %q, want attachment", cfg.Compose.Forward)
	}
	if _, err := Load(write(t, "[compose]\nforward = \"eml\"\n")); err == nil {
		t.Fatal("an unknown forward shape must be a load error")
	}
}

func TestLoadAIUnknownTypeErrors(t *testing.T) {
	_, err := Load(write(t, `
[ai.bad]
type = "gemini"
model = "x"
`))
	if err == nil || !strings.Contains(err.Error(), "ai.bad") {
		t.Fatalf("unknown provider type must error naming the provider, got: %v", err)
	}
}

// TestLoadCrmHubspot pins the [crm] section: provider routes the engine
// (NOT the [ai] registry), and the per-vendor params live in the nested
// [crm.hubspot] table - ai names a configured [ai] entry, token_cmd is a
// tokenized argv (F4 - never a shell string), marker_property overrides
// the default, and created_after carries an RFC3339 instant.
func TestLoadCrmHubspot(t *testing.T) {
	cfg, err := Load(write(t, `
[ai.deepseek]
type = "openai"
model = "deepseek-chat"

[crm]
provider = "hubspot"

[crm.hubspot]
ai = "deepseek"
token_cmd = ["gpg", "-q", "-d", "/home/alpha/.hubspot/token.gpg"]
marker_property = "hubspot_followed_up"
created_after = "2024-01-02T15:04:05Z"
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Crm.Provider != "hubspot" {
		t.Fatalf("crm.provider = %q", cfg.Crm.Provider)
	}
	h := cfg.Crm.Hubspot
	if h == nil {
		t.Fatal("[crm.hubspot] must decode into the nested struct")
	}
	if h.AI != "deepseek" || h.MarkerProperty != "hubspot_followed_up" {
		t.Fatalf("crm.hubspot = %+v", h)
	}
	if len(h.TokenCmd) != 4 || h.TokenCmd[3] != "/home/alpha/.hubspot/token.gpg" {
		t.Fatalf("crm.hubspot token_cmd = %v", h.TokenCmd)
	}
	if h.CreatedAfter != "2024-01-02T15:04:05Z" {
		t.Fatalf("crm.hubspot created_after = %q", h.CreatedAfter)
	}
}

// TestLoadCrmEmptyDormant: an empty or absent [crm] section loads and
// stays dormant - no provider, and Hubspot stays nil (a pointer table
// only allocates when [crm.hubspot] is present).
func TestLoadCrmEmptyDormant(t *testing.T) {
	cfg, err := Load(write(t, "[crm]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Crm.Provider != "" || cfg.Crm.Hubspot != nil {
		t.Fatalf("empty [crm] must stay dormant, got %+v", cfg.Crm)
	}
	if cfg, err := Load(t.TempDir()); err != nil {
		t.Fatal(err)
	} else if cfg.Crm.Provider != "" || cfg.Crm.Hubspot != nil {
		t.Fatalf("absent [crm] must stay dormant, got %+v", cfg.Crm)
	}
}

// TestLoadCrmHubspotMarkerPropertyDefault: omitting marker_property keeps
// the default - a present [crm.hubspot] table materializes it, like the
// flat defaults Default() carries for the value sections.
func TestLoadCrmHubspotMarkerPropertyDefault(t *testing.T) {
	cfg, err := Load(write(t, `
[crm]
provider = "hubspot"

[crm.hubspot]
token_cmd = ["hubspot-token"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Crm.Hubspot == nil || cfg.Crm.Hubspot.MarkerProperty != DefaultHubspotMarkerProperty {
		t.Fatalf("blank marker_property = %+v, want %q", cfg.Crm.Hubspot, DefaultHubspotMarkerProperty)
	}
}

// TestLoadCrmUnknownKeyErrors: a typo in [crm] is a load error (strict,
// R8) - a silently dead section would hide a misconfigured workflow.
func TestLoadCrmUnknownKeyErrors(t *testing.T) {
	_, err := Load(write(t, `
[crm]
providor = "hubspot"
`))
	if err == nil || !strings.Contains(err.Error(), "providor") {
		t.Fatalf("unknown crm key must be a load error naming it, got: %v", err)
	}
}

// TestLoadCrmHubspotUnknownKeyErrors: a typo inside [crm.hubspot] is a
// load error naming it (the strict per-vendor rule).
func TestLoadCrmHubspotUnknownKeyErrors(t *testing.T) {
	_, err := Load(write(t, `
[crm.hubspot]
marker_propertyy = "x"
`))
	if err == nil || !strings.Contains(err.Error(), "marker_propertyy") {
		t.Fatalf("unknown crm.hubspot key must be a load error naming it, got: %v", err)
	}
}

// TestLoadCrmUnknownVendorTableErrors: a [crm.<vendor>] table with no
// sibling struct is an unknown-key load error (the per-vendor tables
// parse strictly until a struct exists).
func TestLoadCrmUnknownVendorTableErrors(t *testing.T) {
	_, err := Load(write(t, `
[crm.salesforce]
token_cmd = ["sf-token"]
`))
	if err == nil || !strings.Contains(err.Error(), "crm.salesforce") {
		t.Fatalf("unknown [crm.*] table must be a load error naming it, got: %v", err)
	}
}

func TestLoadCrmHubspotInvalidCreatedAfterErrors(t *testing.T) {
	_, err := Load(write(t, `
[crm.hubspot]
token_cmd = ["hubspot-token"]
created_after = "2024-01-02"
`))
	if err == nil || !strings.Contains(err.Error(), "created_after") {
		t.Fatalf("non-RFC3339 created_after must be a load error, got: %v", err)
	}
}

// TestLoadCrmHubspotAccount pins the [crm.hubspot] account key: it names
// the mail account whose context file and [ai-data] grant the draft leg
// uses; a name that does not match a configured [accounts] entry is a
// load error, not a silent empty grant.
func TestLoadCrmHubspotAccount(t *testing.T) {
	cfg, err := Load(write(t, `
[accounts.gmail]
from = "You <you@gmail.com>"

[ai.deepseek]
type = "openai"
model = "deepseek-chat"

[crm]
provider = "hubspot"

[crm.hubspot]
ai = "deepseek"
token_cmd = ["gpg", "-q", "-d", "/home/alpha/.hubspot/token.gpg"]
account = "gmail"
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Crm.Hubspot.Account != "gmail" {
		t.Fatalf("crm.hubspot.account = %q, want gmail", cfg.Crm.Hubspot.Account)
	}
}

func TestLoadCrmHubspotUnknownAccountErrors(t *testing.T) {
	_, err := Load(write(t, `
[ai.deepseek]
type = "openai"
model = "deepseek-chat"

[crm]
provider = "hubspot"

[crm.hubspot]
ai = "deepseek"
token_cmd = ["gpg", "-q", "-d", "/home/alpha/.hubspot/token.gpg"]
account = "nonesuch"
`))
	if err == nil {
		t.Fatal("Load = nil, want the unknown-account error")
	}
	if !strings.Contains(err.Error(), `"nonesuch"`) {
		t.Errorf("error = %q, want it to name the account", err)
	}
}

// TestLoadCrmHubspotUnknownAIErrors: ai naming a missing [ai] entry is a
// load error naming it (empty ai is allowed - resolveAIProvider falls
// back later).
func TestLoadCrmHubspotUnknownAIErrors(t *testing.T) {
	_, err := Load(write(t, `
[crm]
provider = "hubspot"

[crm.hubspot]
ai = "nonesuch"
token_cmd = ["hubspot-token"]
`))
	if err == nil || !strings.Contains(err.Error(), "nonesuch") {
		t.Fatalf("ai naming a missing [ai] entry must error naming it, got: %v", err)
	}
}

// TestLoadCrmHubspotBlankTokenCmdErrors: a blank token_cmd argv element
// is a load error (mirror the ai pass_cmd rule); an empty argv is
// allowed - an absent or empty [crm] loads dormant.
func TestLoadCrmHubspotBlankTokenCmdErrors(t *testing.T) {
	_, err := Load(write(t, `
[crm.hubspot]
token_cmd = ["hubspot-token", ""]
`))
	if err == nil || !strings.Contains(err.Error(), "token_cmd") {
		t.Fatalf("blank token_cmd argv element must be a load error, got: %v", err)
	}
}

// TestLoadCrmProviderWithoutTableErrors: provider naming "hubspot"
// requires the [crm.hubspot] table to exist (Hubspot != nil); a bare
// provider is a load error naming the missing table.
func TestLoadCrmProviderWithoutTableErrors(t *testing.T) {
	_, err := Load(write(t, `
[crm]
provider = "hubspot"
`))
	if err == nil || !strings.Contains(err.Error(), "[crm.hubspot]") {
		t.Fatalf("provider without a [crm.hubspot] table must error, got: %v", err)
	}
}

// TestLoadCrmUnknownProviderErrors: a non-empty provider naming a vendor
// with no config table is a load error naming it.
func TestLoadCrmUnknownProviderErrors(t *testing.T) {
	_, err := Load(write(t, `
[crm]
provider = "salesforce"
`))
	if err == nil || !strings.Contains(err.Error(), "salesforce") {
		t.Fatalf("provider naming an unknown vendor must error naming it, got: %v", err)
	}
}

// TestLoadOpener pins the opener key (the pager F key's urlopener):
// the value decodes as argv - the url is appended as the last element
// at open time (F4, never shell-interpolated) - and an empty argv is
// a load error.
func TestLoadOpener(t *testing.T) {
	cfg, err := Load(write(t, `
opener = ["w3m", "-dump"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Opener) != 2 || cfg.Opener[0] != "w3m" || cfg.Opener[1] != "-dump" {
		t.Fatalf("opener = %v", cfg.Opener)
	}
}

func TestLoadOpenerEmptyArgvErrors(t *testing.T) {
	_, err := Load(write(t, `
opener = [""]
`))
	if err == nil || !strings.Contains(err.Error(), "opener") {
		t.Fatalf("empty argv must error, got: %v", err)
	}
}

// TestLoadPagerDefaultViews pins the [pager] default-views table: the
// open key resolves the thread's sender domain against it (html opens
// in the html view, plain keeps the default). Both values load;
// anything else is a load error naming the domain.
func TestLoadPagerDefaultViews(t *testing.T) {
	cfg, err := Load(write(t, `
[pager]
default-views = { "alpha.example.com" = "html", "atlas.example.com" = "plain" }
`))
	if err != nil {
		t.Fatal(err)
	}
	if v := cfg.Pager.DefaultViews["alpha.example.com"]; v != "html" {
		t.Fatalf("alpha.example.com = %q, want html", v)
	}
	if v := cfg.Pager.DefaultViews["atlas.example.com"]; v != "plain" {
		t.Fatalf("atlas.example.com = %q, want plain", v)
	}
}

// Tracking images require explicit permission.
func TestLoadPagerImageSettings(t *testing.T) {
	cfg, err := Load(write(t, `
[pager]
allow-tracking-images = true
`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Pager.AllowTrackingImages {
		t.Fatal("allow-tracking-images must load as true")
	}

	// Tracking pixels remain blocked by default.
	def, err := Load(write(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if def.Pager.AllowTrackingImages {
		t.Fatal("default must block tracking images")
	}
}

func TestLoadPagerDefaultViewsInvalid(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"bad value", `default-views = { "alpha.example.com" = "markdown" }`},
		{"empty domain", `default-views = { "" = "html" }`},
	} {
		_, err := Load(write(t, "[pager]\n"+tc.body+"\n"))
		if err == nil || !strings.Contains(err.Error(), "default-views") {
			t.Fatalf("%s: must error naming default-views, got: %v", tc.name, err)
		}
	}
}

func TestLoadNotify(t *testing.T) {
	cfg, err := Load(write(t, `
[notify]
command = ["notify-send", "notmutt", "{count} new mail"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Notify.Command) != 3 || cfg.Notify.Command[2] != "{count} new mail" {
		t.Fatalf("notify = %+v", cfg.Notify.Command)
	}
}

func TestLoadNotifyEmptyArgvErrors(t *testing.T) {
	_, err := Load(write(t, `
[notify]
command = [""]
`))
	if err == nil {
		t.Fatal("expected error for an empty command element")
	}
}

func TestLoadNotifyFields(t *testing.T) {
	cfg, err := Load(write(t, `
[notify]
backend = "command"
priority = ["urgent"]
max = 5
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.Backend != "command" || len(cfg.Notify.Priority) != 1 || cfg.Notify.Max != 5 {
		t.Fatalf("notify = %+v", cfg.Notify)
	}
	for _, b := range []string{"", "beeep"} { // auto and explicit both load
		if _, err := Load(write(t, "[notify]\nbackend = \""+b+"\"\n")); err != nil {
			t.Fatalf("backend %q: %v", b, err)
		}
	}
}

func TestLoadNotifyUnknownBackendErrors(t *testing.T) {
	_, err := Load(write(t, `
[notify]
backend = "carrier-pigeon"
`))
	if err == nil || !strings.Contains(err.Error(), "carrier-pigeon") {
		t.Fatalf("unknown backend must error naming it, got: %v", err)
	}
}

func TestLoadNotifyBadValuesError(t *testing.T) {
	for _, toml := range []string{
		"[notify]\nmax = -1\n",
		"[notify]\npriority = [\"\"]\n",
	} {
		if _, err := Load(write(t, toml)); err == nil {
			t.Fatalf("expected error for: %s", toml)
		}
	}
}

func TestDefaultNotify(t *testing.T) {
	cfg := Default()
	if cfg.Notify.Backend != "" || cfg.Notify.Max != 3 {
		t.Fatalf("default notify = %+v", cfg.Notify)
	}
	// the notification scope defaults to unread inbox mail
	if len(cfg.Notify.Tags) != 2 || cfg.Notify.Tags[0] != "inbox" || cfg.Notify.Tags[1] != "unread" {
		t.Fatalf("default notify tags = %v, want [inbox unread]", cfg.Notify.Tags)
	}
}

// TestLoadNotifyTagsOverride: the user config's [notify] tags replace
// the base.toml default (the whole section is user data, ready for
// override - the same overlay the binding schemes use).
func TestLoadNotifyTagsOverride(t *testing.T) {
	cfg, err := Load(write(t, "[notify]\ntags = [\"work\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Notify.Tags) != 1 || cfg.Notify.Tags[0] != "work" {
		t.Fatalf("notify tags override = %v, want [work]", cfg.Notify.Tags)
	}
}

func TestLoadNotificationSplit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notification.toml"), []byte(`[notify]
tags = ["inbox", "unread"]
[notify.normal]
max = 2
[notify.important]
match-tags = ["important", "vip"]
`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.Normal.Max == nil || *cfg.Notify.Normal.Max != 2 || len(cfg.Notify.Important.MatchTags) != 2 {
		t.Fatalf("notification split = %+v", cfg.Notify)
	}
}

func TestLoadUnknownKeyErrors(t *testing.T) {
	_, err := Load(write(t, "\n[ui]\nkeymap = \"vim\"\nksy = true\n"))
	if err == nil {
		t.Fatal("expected error for unknown key")
	}
	if !strings.Contains(err.Error(), "ksy") {
		t.Fatalf("error must name the key, got: %v", err)
	}
}

func TestLoadInvalidEnum(t *testing.T) {
	_, err := Load(write(t, "\n[ui]\nkeymap = \"vi\"\n"))
	if err == nil {
		t.Fatal("expected error for invalid keymap")
	}
}

func TestLoadRejectsWrongBindingFlagType(t *testing.T) {
	_, err := Load(write(t, "\n[schemes.vim.index]\n\"x\" = { fun = \"quit\", show = \"true\" }\n"))
	if err == nil {
		t.Fatal("string show flag bypassed keymap validation")
	}
}

func TestLoadUILanguage(t *testing.T) {
	cfg, err := Load(write(t, "\n[ui]\nkeymap = \"vim\"\nlanguage = \"de\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Language != "de" {
		t.Fatalf("language = %q", cfg.UI.Language)
	}
	if _, err := Load(write(t, "\n[ui]\nlanguage = \"not a language\"\n")); err == nil {
		t.Fatal("expected error for invalid language tag")
	}
}

func TestLoadDefaultsWhenMissing(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Keymap != "vim" {
		t.Fatalf("default keymap = %q", cfg.UI.Keymap)
	}
	if _, ok := cfg.Views["inbox"]; !ok {
		t.Fatal("default view missing")
	}
}

func TestLoadEmptyViewQueryErrors(t *testing.T) {
	_, err := Load(write(t, "\n[view.x]\nquery = \"\"\n"))
	if err == nil {
		t.Fatal("expected error for empty view query")
	}
}

func TestLoadThreadsFalseOverridesDefault(t *testing.T) {
	cfg, err := Load(write(t, `
[view.inbox]
query = "tag:inbox"
threads = false
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Views["inbox"].Threads {
		t.Fatal("threads = false must override the default true")
	}
}

func TestDefaultTagGroups(t *testing.T) {
	cfg := Default()
	g, ok := cfg.TagGroups["folder"]
	if !ok {
		t.Fatal("folder group missing from default")
	}
	if !slices.Equal(g.Tags, []string{"inbox", "archive", "deleted", "sent", "draft", "pending", "spam"}) {
		t.Fatalf("folder group = %v", g.Tags)
	}
}

func TestTagGroupListSorted(t *testing.T) {
	cfg := Default()
	cfg.TagGroups = map[string]core.TagGroup{
		"z": {Tags: []string{"x"}},
		"a": {Tags: []string{"y"}},
	}
	got := cfg.TagGroupList()
	if got[0].Tags[0] != "y" || got[1].Tags[0] != "x" {
		t.Fatalf("TagGroupList not sorted: %v", got)
	}
}

func TestLoadUnknownTagGroupKey(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(p, []byte("[tag-groups.folder]\ntags = [\"inbox\"]\nbogus = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("unknown key must error, got %v", err)
	}
}

func TestValidateTagGroup(t *testing.T) {
	cfg := Default()
	cfg.TagGroups["empty"] = core.TagGroup{}
	if err := validate(cfg); err == nil {
		t.Fatal("empty group must error")
	}
	cfg.TagGroups["empty"] = core.TagGroup{Tags: []string{"a", "a"}}
	if err := validate(cfg); err == nil {
		t.Fatal("duplicate member must error")
	}
	cfg.TagGroups["empty"] = core.TagGroup{Tags: []string{" "}}
	if err := validate(cfg); err == nil {
		t.Fatal("blank tag name must error")
	}
	cfg = Default()
	cfg.TagGroups["other"] = core.TagGroup{Tags: []string{"inbox"}}
	if err := validate(cfg); err == nil {
		t.Fatal("a tag in multiple groups must error")
	}
	cfg = Default()
	cfg.TagGroups["other"] = core.TagGroup{Tags: []string{"wip"}}
	if err := validate(cfg); err != nil {
		t.Fatalf("disjoint groups must pass: %v", err)
	}
}

func TestLoadSendDefaults(t *testing.T) {
	cfg := Default()
	if cfg.Send.Command != "msmtp" || !slices.Equal(cfg.Send.Args, []string{"--read-envelope-from"}) {
		t.Fatalf("default send = %+v", cfg.Send)
	}
}

func TestSendOverrides(t *testing.T) {
	cfg, err := Load(write(t, `
[send]
command = "stub-send"
args = ["-v"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Send.Command != "stub-send" || !slices.Equal(cfg.Send.Args, []string{"-v"}) {
		t.Fatalf("send overrides = %+v", cfg.Send)
	}
}

func TestValidateSendCommand(t *testing.T) {
	_, err := Load(write(t, "\n[send]\ncommand = \"\"\n"))
	if err == nil || !strings.Contains(err.Error(), "send.command") {
		t.Fatalf("want send.command error, got %v", err)
	}
}

func TestRefreshDefaultInterval(t *testing.T) {
	cfg := Default()
	if cfg.Refresh.Interval != 20 {
		t.Fatalf("default refresh interval = %d", cfg.Refresh.Interval)
	}
}

func TestRefreshIntervalOverride(t *testing.T) {
	cfg, err := Load(write(t, "\n[refresh]\ninterval = 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Refresh.Interval != 3 {
		t.Fatalf("refresh interval = %d", cfg.Refresh.Interval)
	}
}

func TestRefreshIntervalDisabled(t *testing.T) {
	cfg, err := Load(write(t, "\n[refresh]\ninterval = 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Refresh.Interval != 0 {
		t.Fatalf("interval 0 must load as disabled, got %d", cfg.Refresh.Interval)
	}
}

func TestRefreshIntervalNegativeErrors(t *testing.T) {
	_, err := Load(write(t, "\n[refresh]\ninterval = -1\n"))
	if err == nil || !strings.Contains(err.Error(), "refresh.interval") {
		t.Fatalf("want refresh.interval error, got %v", err)
	}
}

func TestAccountSendFields(t *testing.T) {
	cfg, err := Load(write(t, `
[accounts.gmail]
from = "Sender <sender@example.com>"
default_signature = "gmail"
`))
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Accounts["gmail"]
	if a.From != "Sender <sender@example.com>" || a.DefaultSignature != "gmail" {
		t.Fatalf("account send fields = %+v", a)
	}
}

func TestDefaultBindings(t *testing.T) {
	cfg := Default()
	// the default bindings ARE the embedded vim scheme (base.toml),
	// context for context - the Go side derives, never re-declares
	compiled, err := keymap.Compile(baseConfig.Schemes["vim"], contextParents)
	if err != nil {
		t.Fatal(err)
	}
	bs := compiled.Bindings
	// the per-account goto keys derive from the accounts table, not the
	// base scheme: drop them before the equality check
	for key := range cfg.DerivedGKeys {
		delete(cfg.Bindings["index"], key)
	}
	if !maps.EqualFunc(cfg.Bindings, bs, maps.Equal) {
		t.Fatalf("default bindings = %v, want the embedded vim scheme %v", cfg.Bindings, baseConfig.Schemes["vim"])
	}
	// the derived table is a clone: rebinding a Default never touches
	// the scheme the next Default hands out
	cfg.Bindings["index"]["j"] = "mutated"
	if next := Default(); next.Bindings["index"]["j"] != "cursor-down" {
		t.Fatalf("Default must hand out fresh bindings, got %q", next.Bindings["index"]["j"])
	}
	wantCompose := map[string]string{
		"j": "form-down", "k": "form-up", "down": "form-down", "up": "form-up",
		"ctrl+d": "half-page-down", "ctrl+u": "half-page-up",
		"t": "edit-to", "s": "edit-subject", "f": "edit-from",
		"c": "edit-cc", "b": "edit-bcc", "r": "edit-replyto", "S": "security",
		"e": "edit", "a": "attach", "tab": "attach", "d": "detach",
		"A": "account", "C": "signature", "y": "send", "P": "schedule", "q": "abort",
		"pgdown": "page-down", "pgup": "page-up",
		"[": "tab-prev", "]": "tab-next",
		"?": "help", "~": "log", ":": "command", "T": "tasks",
	}
	if !maps.Equal(cfg.Bindings["compose"], wantCompose) {
		t.Fatalf("default compose bindings = %v, want %v", cfg.Bindings["compose"], wantCompose)
	}
	wantFuzzy := map[string]string{
		"j": "fuzzy-down", "k": "fuzzy-up", "down": "fuzzy-down", "up": "fuzzy-up",
		"ctrl+n": "fuzzy-down", "ctrl+p": "fuzzy-up",
		"enter": "fuzzy-select", "esc": "fuzzy-cancel",
		"right": "fuzzy-select", "left": "fuzzy-updir", "t": "fuzzy-mark",
	}
	if !maps.Equal(cfg.Bindings["fuzzy"], wantFuzzy) {
		t.Fatalf("default fuzzy bindings = %v, want %v", cfg.Bindings["fuzzy"], wantFuzzy)
	}
}

func TestPagerInheritsIndex(t *testing.T) {
	cfg := Default()
	// the pager inherits index keys it does not bind, so mail actions work there
	if act := cfg.Bindings["pager"]["r"]; act != "reply" {
		t.Fatalf("pager must inherit index r=reply, got %q", act)
	}
	if act := cfg.Bindings["pager"]["d"]; act != "delete" {
		t.Fatalf("pager must inherit index d=delete, got %q", act)
	}
	// view-only index actions (marked inherit=false) never reach the pager
	for key := range map[string]string{"$": "apply", "/": "search", "=": "refresh"} {
		if act, ok := cfg.Bindings["pager"][key]; ok {
			t.Fatalf("pager must not inherit index %s, got %s", key, act)
		}
	}
	// the pager's own binding wins over the inherited one
	if act := cfg.Bindings["pager"]["j"]; act != "scroll-down" {
		t.Fatalf("pager override j must win, got %q", act)
	}
	// inheritance is one-way: the index never picks up a pager-only key
	if _, ok := cfg.Bindings["index"]["alt+i"]; ok {
		t.Fatalf("index must not inherit a pager-only key")
	}
}

func TestKeymapSchemes(t *testing.T) {
	cfg := Default()
	if cfg.Bindings["index"]["j"] != "cursor-down" {
		t.Fatalf("vim defaults missing: %v", cfg.Bindings["index"])
	}
	cfg, err := Load(write(t, "\n[ui]\nkeymap = \"emacs\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bindings["index"]["ctrl+n"] != "cursor-down" {
		t.Fatalf("emacs index defaults missing: %v", cfg.Bindings["index"])
	}
	if cfg.Bindings["index"]["j"] != "" {
		t.Fatalf("emacs scheme must not carry vim keys: %v", cfg.Bindings["index"])
	}
	if cfg.Bindings["compose"]["ctrl+n"] != "form-down" {
		t.Fatalf("emacs compose movement missing: %v", cfg.Bindings["compose"])
	}
	if cfg.Bindings["compose"]["ctrl+v"] != "page-down" ||
		cfg.Bindings["compose"]["alt+v"] != "page-up" ||
		cfg.Bindings["compose"]["pgdown"] != "page-down" ||
		cfg.Bindings["compose"]["pgup"] != "page-up" {
		t.Fatalf("emacs compose scroll keys missing: %v", cfg.Bindings["compose"])
	}
	for _, tc := range []struct{ key, fun string }{
		{"c", "edit-cc"}, {"b", "edit-bcc"}, {"r", "edit-replyto"}, {"S", "security"},
	} {
		if cfg.Bindings["compose"][tc.key] != tc.fun {
			t.Fatalf("emacs compose %s must map to %s: %v", tc.key, tc.fun, cfg.Bindings["compose"])
		}
	}
}

func TestFormNavDescriptions(t *testing.T) {
	cfg := Default()
	if cfg.Descriptions["form-down"] != "Move to the next attachment" ||
		cfg.Descriptions["form-up"] != "Move to the previous attachment" {
		t.Fatalf("form nav descs must describe the attachment list: %v", cfg.Descriptions)
	}
}

func TestKeymapFileOverlay(t *testing.T) {
	cfg, err := Load(write(t, `
[ui]
keymap = "emacs"
[schemes.emacs.index]
q = "open"
[schemes.emacs.pager]
q = "back"
`))
	if err != nil {
		t.Fatal(err)
	}
	// the file overrides per key on top of the scheme; untouched keys
	// and contexts keep the scheme defaults
	if cfg.Bindings["index"]["q"] != "open" || cfg.Bindings["index"]["ctrl+n"] != "cursor-down" {
		t.Fatalf("index overlay wrong: %v", cfg.Bindings["index"])
	}
	if cfg.Bindings["pager"]["q"] != "back" || cfg.Bindings["pager"]["ctrl+g"] != "back" {
		t.Fatalf("pager overlay wrong: %v", cfg.Bindings["pager"])
	}
	// scheme defaults still present, no vim leakage
	if cfg.Bindings["index"]["j"] != "" {
		t.Fatalf("emacs scheme must not carry vim keys after overlay: %v", cfg.Bindings["index"])
	}
}

func TestLoadUnknownBindingKey(t *testing.T) {
	// binding keys inside a map field are arbitrary by design (rebinding),
	// so strict load catches typo'd table names at the section level
	_, err := Load(write(t, "\n[binding.index]\nq = \"quit\"\n"))
	if err == nil {
		t.Fatal("expected error for unknown key")
	}
	if !strings.Contains(err.Error(), "binding") {
		t.Fatalf("error must name the key, got: %v", err)
	}
}

func TestValidateBindings(t *testing.T) {
	cfg := Default()
	cfg.Schemes["vim"]["index"] = map[string]keymap.Binding{}
	if err := validate(cfg); err == nil {
		t.Fatal("empty context must error")
	}
	cfg.Schemes["vim"]["index"] = map[string]keymap.Binding{"": {Fun: "archive"}}
	if err := validate(cfg); err == nil {
		t.Fatal("blank key must error")
	}
	cfg.Schemes["vim"]["index"] = map[string]keymap.Binding{"x": {Fun: " "}}
	if err := validate(cfg); err == nil {
		t.Fatal("blank action must error")
	}
}

func TestValidateUnknownBindingContext(t *testing.T) {
	cfg := Default()
	cfg.Schemes["vim"]["indicx"] = map[string]keymap.Binding{"q": {Fun: "quit"}}
	if err := validate(cfg); err == nil || !strings.Contains(err.Error(), "indicx") {
		t.Fatalf("unknown context must error naming it, got %v", err)
	}
}

func TestLoadUnknownBindingContext(t *testing.T) {
	_, err := Load(write(t, "\n[schemes.vim.indicx]\nq = \"quit\"\n"))
	if err == nil {
		t.Fatal("unknown binding context must error")
	}
	if !strings.Contains(err.Error(), "indicx") {
		t.Fatalf("error must name the context, got: %v", err)
	}
}

// TestBindingEntryForms pins the three entry shapes (string, array,
// table) and the derived descriptions: the help vocabulary comes from
// the scheme entries - the selected scheme's descs first, the other
// schemes as fallback - and a stale [descriptions] block fails load.
func TestBindingEntryForms(t *testing.T) {
	cfg, err := Load(write(t, `
[schemes.vim.index]
"plain" = "open"
"arr" = ["quit", "Leave the program"]
"tab" = { fun = "archive", desc = "Peek" }

[schemes.emacs.index]
"ctrl+q" = ["quit", "Emacs quits differently"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bindings["index"]["plain"] != "open" || cfg.Bindings["index"]["arr"] != "quit" || cfg.Bindings["index"]["tab"] != "archive" {
		t.Fatalf("all entry forms must bind their action: %v", cfg.Bindings["index"])
	}
	if e := cfg.Schemes["vim"]["index"]["arr"]; e.Fun != "quit" || e.Desc != "Leave the program" {
		t.Fatalf("array entry must carry fun and desc, got %+v", e)
	}
	if e := cfg.Schemes["vim"]["index"]["tab"]; e.Fun != "archive" || e.Desc != "Peek" {
		t.Fatalf("table entry must carry fun and desc, got %+v", e)
	}
	// the selected scheme's desc wins; other schemes only fill gaps
	if cfg.Descriptions["quit"] != "Leave the program" {
		t.Fatalf("vim desc must win over the emacs one, got %q", cfg.Descriptions["quit"])
	}
	if cfg.Descriptions["archive"] != "Peek" {
		t.Fatalf("desc must derive from the table entry, got %q", cfg.Descriptions["archive"])
	}
	if cfg.Descriptions["open"] != "Open the message under the cursor" {
		t.Fatalf("an action without its own desc inherits the scheme default: %q", cfg.Descriptions["open"])
	}
	// a scheme switch re-derives: the emacs desc wins under emacs
	cfg, err = Load(write(t, `
[ui]
keymap = "emacs"
[schemes.emacs.index]
"ctrl+q" = ["quit", "Emacs quits differently"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Descriptions["quit"] != "Emacs quits differently" {
		t.Fatalf("the selected keymap's desc must win, got %q", cfg.Descriptions["quit"])
	}
	if cfg.Descriptions["open"] != "Open the message under the cursor" {
		t.Fatalf("unset emacs descs inherit the vim scheme: %q", cfg.Descriptions["open"])
	}
}

// TestBindingShowFlag pins the show flag: the table form carries it,
// the derived Shown set follows the selected keymap, the binding stays
// in the dispatch surface and the help vocabulary, and the retired
// hidden flag is a load error (the flip is opt-in, old configs fail
// loudly).
func TestBindingShowFlag(t *testing.T) {
	cfg, err := Load(write(t, `
[schemes.vim.index]
"ctrl+d" = { fun = "half-page-down", desc = "Scroll down half a page", show = true }
"x" = { fun = "open", desc = "Not shown" }
`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Shown["index"]["ctrl+d"] {
		t.Fatal("a show-marked key must land in the derived set")
	}
	if cfg.Shown["index"]["x"] {
		t.Fatal("a key without the flag must not be shown")
	}
	if cfg.Bindings["index"]["ctrl+d"] != "half-page-down" {
		t.Fatal("an unshown binding must stay in the dispatch surface")
	}
	if cfg.Descriptions["half-page-down"] == "" {
		t.Fatal("an unshown binding keeps its description")
	}
	if _, err := Load(write(t, `
[schemes.vim.index]
"ctrl+d" = { fun = "half-page-down", hidden = true }
`)); err == nil {
		t.Fatal("the retired hidden flag must be a load error")
	}
}

// TestDefaultShownSet pins the base schemes: the keyhint row shows only
// the command surface - the movement keys (j/k, arrows, ctrl+n/ctrl+p,
// enter), the paging keys and g g/G stay out of it in every context and
// both keymaps; the command keys (quit/back/send, ...) are shown.
func TestDefaultShownSet(t *testing.T) {
	cfg := Default()
	for _, ctx := range []string{"index", "pager", "compose", "fuzzy"} {
		for _, k := range []string{"j", "k", "up", "down", "ctrl+n", "ctrl+p", "ctrl+d", "pgdown"} {
			if cfg.Shown[ctx][k] {
				t.Fatalf("generic key %q must stay out of the vim %s hint", k, ctx)
			}
		}
	}
	for _, k := range []string{"enter", "g g", "G"} {
		if cfg.Shown["index"][k] {
			t.Fatalf("generic navigation key %q must stay out of the index hint", k)
		}
	}
	if !cfg.Shown["index"]["q"] || !cfg.Shown["pager"]["q"] || !cfg.Shown["compose"]["y"] || !cfg.Shown["fuzzy"]["enter"] {
		t.Fatal("the command keys must be shown")
	}
	emacs, err := keymap.Compile(Default().Schemes["emacs"], contextParents)
	if err != nil {
		t.Fatal(err)
	}
	emacsShown := emacs.Shown
	for _, ctx := range []string{"pager", "compose", "fuzzy"} {
		for _, k := range []string{"j", "k", "up", "down", "ctrl+n", "ctrl+p", "ctrl+v", "pgdown"} {
			if emacsShown[ctx][k] {
				t.Fatalf("generic key %q must stay out of the emacs %s hint", k, ctx)
			}
		}
	}
	for _, k := range []string{"j", "k", "up", "down", "ctrl+n", "ctrl+p", "pgdown"} {
		if emacsShown["index"][k] {
			t.Fatalf("generic key %q must stay out of the emacs index hint", k)
		}
	}
	// in the emacs index ctrl+v is a command (collapse-all), not the
	// hidden paging key it is in pager/compose
	if !emacsShown["index"]["ctrl+v"] {
		t.Fatal("emacs index ctrl+v must show as the collapse-all command")
	}
	if !emacsShown["index"]["q"] || !emacsShown["compose"]["t"] {
		t.Fatal("the emacs command keys must be shown")
	}
}

func TestBindingEntryBadShapes(t *testing.T) {
	for _, file := range []string{
		`[schemes.vim.index]
"x" = ["only-fun"]`,
		`[schemes.vim.index]
"x" = { wrong = "key" }`,
	} {
		if _, err := Load(write(t, file)); err == nil {
			t.Fatalf("bad entry shape must error: %s", file)
		}
	}
}

func TestLoadStaleDescriptionsBlock(t *testing.T) {
	// the [descriptions] block is gone: descriptions live on the
	// binding entries, so a stale block must fail load loudly (strict,
	// R8) instead of silently no-oping
	if _, err := Load(write(t, "\n[descriptions]\n\"quit\" = \"Leave\"\n")); err == nil || !strings.Contains(err.Error(), "descriptions") {
		t.Fatalf("a stale [descriptions] table must error naming it, got %v", err)
	}
}

func TestDefaultTagActions(t *testing.T) {
	cfg := Default()
	// the tag actions come from the embedded base (base.toml), like
	// the schemes and descriptions
	if !maps.Equal(cfg.TagActions, baseConfig.TagActions) {
		t.Fatalf("default tag actions = %v, want the embedded base's %v", cfg.TagActions, baseConfig.TagActions)
	}
	if cfg.TagActions["toggle-read"] != "unread" {
		t.Fatalf("toggle-read must map to unread, got %q", cfg.TagActions["toggle-read"])
	}
}

func TestLoadStaleBindingsKey(t *testing.T) {
	// the [bindings] table is gone: schemes replaced it, so a stale
	// table must fail load loudly (strict, R8) instead of silently
	// no-oping a user's rebinding
	if _, err := Load(write(t, "\n[bindings.index]\nj = \"cursor-up\"\n")); err == nil || !strings.Contains(err.Error(), "bindings") {
		t.Fatalf("a stale [bindings] table must error naming it, got %v", err)
	}
}

func TestValidateTagAction(t *testing.T) {
	cfg := Default()
	cfg.TagActions[""] = "x"
	if err := validate(cfg); err == nil {
		t.Fatal("blank action name must error")
	}
	cfg = Default()
	cfg.TagActions["x"] = " "
	if err := validate(cfg); err == nil {
		t.Fatal("blank tag value must error")
	}
}

// writeThemeFile writes a theme fixture into a fresh temp dir. Default()
// already provides the inbox view, so fixtures need no view table; the
// keymap defaults to "vim".
func writeThemeFile(t *testing.T, body string) string {
	t.Helper()
	return write(t, body)
}

func TestThemeStrictLoad(t *testing.T) {
	write := func(name, body string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	for name, tc := range map[string]struct{ body, want string }{
		"unknown key":     {"[theme.dark]\nnonesuch = { fg = \"base00\" }", "unknown key"},
		"unknown palette": {"[theme.dark]\nstatus = { fg = \"base99\" }", "base99"},
		"bad hex":         {"[palette]\nbase00 = \"zzz\"", "base00"},
		"bad attr":        {"[theme.dark]\nnormal = { attrs = [\"glow\"] }", "glow"},
		"missing variant": {"[theme]\ndefault = \"light\"", "light"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(write(name+".toml", tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestStyleResolutionOrder(t *testing.T) {
	cfg, err := Load(writeThemeFile(t, `
[palette]
base00 = "#21252b"
base05 = "#abb2bf"
base0A = "#e5c07b"
[palette.light]
base00 = "#fafafa"
[theme]
default = "dark"
[theme.dark]
normal = { fg = "base05", bg = "base00" }
status = { fg = "base0A" }
[theme.light]
normal = { fg = "base05", bg = "base00" }
status = { fg = "#ff0000" }
`))
	if err != nil {
		t.Fatal(err)
	}
	// dark: fg (base0A) resolves through the base palette, bg inherits
	// normal's base00 through the base palette
	res, _ := cfg.Theme.Resolved(cfg.Palette, "dark")
	if res["status"].Fg != "#e5c07b" || res["status"].Bg != "#21252b" {
		t.Fatalf("dark resolution: %+v", res["status"])
	}
	// light: the style pins a raw hex, which beats the light palette;
	// bg inherits normal's base00 resolved through the LIGHT palette
	res, _ = cfg.Theme.Resolved(cfg.Palette, "light")
	if res["status"].Fg != "#ff0000" || res["status"].Bg != "#fafafa" {
		t.Fatalf("light resolution: %+v", res["status"])
	}
}

// TestThemeComposeLabel pins the compose.label id: a [theme.dark.compose]
// section with a label style resolves through the palette to the id.
func TestThemeComposeLabel(t *testing.T) {
	cfg, err := Load(writeThemeFile(t, "[theme.dark]\n[theme.dark.compose]\nlabel = { fg = \"base0D\" }"))
	if err != nil {
		t.Fatal(err)
	}
	res, _ := cfg.Theme.Resolved(cfg.Palette, "dark")
	if res["compose.label"].Fg != "#61afef" {
		t.Fatalf("compose.label fg = %q, want the resolved base0D (#61afef)", res["compose.label"].Fg)
	}
}

// TestThemeQueueHeader pins the queue.header id: a [theme.dark.queue] header
// style resolves through the palette; its empty fg/bg inherit normal (apply),
// while the bold attrs survive. The tui renders the CRM queue's column-title
// row with it.
func TestThemeQueueHeader(t *testing.T) {
	cfg, err := Load(writeThemeFile(t, "[theme.dark]\n[theme.dark.queue]\nheader = { attrs = [\"bold\"] }"))
	if err != nil {
		t.Fatal(err)
	}
	res, _ := cfg.Theme.Resolved(cfg.Palette, "dark")
	h, ok := res["queue.header"]
	if !ok {
		t.Fatal("queue.header id not resolved")
	}
	if h.Fg != "#abb2bf" || h.Bg != "#21252b" {
		t.Errorf("queue.header = %+v, want normal's base05/base00 inherited", h)
	}
	if len(h.Attrs) != 1 || h.Attrs[0] != "bold" {
		t.Errorf("queue.header attrs = %v, want [bold]", h.Attrs)
	}
}

func TestThemeQueueUnknownKey(t *testing.T) {
	_, err := Load(writeThemeFile(t, "[theme.dark]\n[theme.dark.queue]\nnonesuch = { fg = \"base0D\" }"))
	if err == nil || !strings.Contains(err.Error(), "queue.nonesuch") {
		t.Fatalf("unknown queue key must be a load error, got %v", err)
	}
}

func TestThemeComposeUnknownKey(t *testing.T) {
	_, err := Load(writeThemeFile(t, "[theme.dark]\n[theme.dark.compose]\nnonesuch = { fg = \"base0D\" }"))
	if err == nil || !strings.Contains(err.Error(), "compose.nonesuch") {
		t.Fatalf("unknown compose key must be a load error, got %v", err)
	}
}

// TestThemeIndexPartialOverlay pins the per-key overlay merge: a
// [theme.dark.index] naming only subject keeps the variant's other
// index styles (R8 merge, not replace).
func TestThemeIndexPartialOverlay(t *testing.T) {
	cfg, err := Load(writeThemeFile(t, `
[theme.dark.index]
subject = { fg = "base0B" }
`))
	if err != nil {
		t.Fatal(err)
	}
	res, _ := cfg.Theme.Resolved(cfg.Palette, "dark")
	if got := res["index.number"].Fg; got != "#5c6370" {
		t.Fatalf("index.number must survive the partial overlay, got %q", got)
	}
	if got := res["index.subject"].Fg; got != "#98c379" {
		t.Fatalf("index.subject must be overridden, got %q", got)
	}
}

func TestValidateTagsMax(t *testing.T) {
	cfg := Default()
	cfg.UI.Tags.Max = 0
	if err := validate(cfg); err == nil || !strings.Contains(err.Error(), "ui.tags.max") {
		t.Fatalf("max 0 must error, got %v", err)
	}
	cfg = Default()
	cfg.UI.Tags.Max = -2
	if err := validate(cfg); err == nil {
		t.Fatal("negative max must error")
	}
}

func TestSetThemeVariant(t *testing.T) {
	cfg := Default()
	cfg.Theme = Theme{Default: "dark", Variants: map[string]StyleTable{
		"dark": {}, "light": {},
	}}
	s := NewStore(cfg)
	got := ""
	s.Subscribe("theme", func() { got = "theme" })
	if err := s.SetThemeVariant("light"); err != nil {
		t.Fatal(err)
	}
	if s.Config().Theme.Default != "light" || got != "theme" {
		t.Fatalf("variant switch: %q %q", s.Config().Theme.Default, got)
	}
	if err := s.SetThemeVariant("nope"); err == nil {
		t.Fatal("unknown variant must error")
	}
}

func TestAccounts(t *testing.T) {
	cfg, err := Load(writeThemeFile(t, `
[accounts.atlas]
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Accounts["atlas"].Tag("atlas") != "atlas" {
		t.Fatalf("account tag defaults to the name: %+v", cfg.Accounts["atlas"])
	}
	// a file adding one account merges over the reference defaults (R8)
	if cfg.Accounts["gmail"].Tag("gmail") != "gmail" {
		t.Fatalf("default accounts survive merge: %+v", cfg.Accounts)
	}
}

func TestAccountFolderOverride(t *testing.T) {
	cfg, err := Load(writeThemeFile(t, `
[accounts.main]
folder = "gmail"
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Accounts["main"].Tag("main"); got != "gmail" {
		t.Fatalf("folder overrides the account tag: want gmail, got %q", got)
	}
}

func TestAccountStrictLoad(t *testing.T) {
	_, err := Load(writeThemeFile(t, `
[accounts.atlas]
nonesuch = "x"
`))
	if err == nil || !strings.Contains(err.Error(), "nonesuch") {
		t.Fatalf("want unknown key error, got %v", err)
	}
}

func TestAccountBlankFolder(t *testing.T) {
	_, err := Load(writeThemeFile(t, `
[accounts.atlas]
folder = ""
`))
	if err == nil || !strings.Contains(err.Error(), "folder") {
		t.Fatalf("want blank folder error, got %v", err)
	}
}

func TestAccountFoldersStrictLoad(t *testing.T) {
	dir := t.TempDir()
	body := `
[accounts.gmail]
folder = "gmail"

[accounts.gmail.folders]
inbox = "INBOX"
deleted = "[Gmail]/Trash"
`
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOTMUTT_CONFIG", dir)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("the setup-generated accounts shape must load strictly: %v", err)
	}
	got := cfg.Accounts["gmail"].Folders
	if got["inbox"] != "INBOX" || got["deleted"] != "[Gmail]/Trash" {
		t.Fatalf("folders = %v, want the detected map", got)
	}
}

func TestFilterDefaults(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Filter.Enabled || !cfg.Filter.DryRun {
		t.Fatalf("filter defaults = enabled %v dry-run %v", cfg.Filter.Enabled, cfg.Filter.DryRun)
	}
}

func TestFilterHeaderRules(t *testing.T) {
	cfg, err := Load(write(t, `
[filter]
enabled = false
dry-run = false

[[filter.header-rules]]
query = "from:*@atlas.example"
add = ["work"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Filter.Enabled || cfg.Filter.DryRun {
		t.Fatalf("filter overrides ignored: %+v", cfg.Filter)
	}
	if len(cfg.Filter.HeaderRules) != 1 || cfg.Filter.HeaderRules[0].Query != "from:*@atlas.example" ||
		len(cfg.Filter.HeaderRules[0].Add) != 1 || cfg.Filter.HeaderRules[0].Add[0] != "work" {
		t.Fatalf("header-rules = %+v", cfg.Filter.HeaderRules)
	}
}

func TestFilterHeaderRuleEmptyQueryErrors(t *testing.T) {
	_, err := Load(write(t, `
[[filter.header-rules]]
query = ""
add = ["work"]
`))
	if err == nil || !strings.Contains(err.Error(), "filter.header-rules") {
		t.Fatalf("empty query must error, got: %v", err)
	}
}

func TestFilterHeaderRuleEmptyAddErrors(t *testing.T) {
	_, err := Load(write(t, `
[[filter.header-rules]]
query = "from:x"
add = []
`))
	if err == nil || !strings.Contains(err.Error(), "add") {
		t.Fatalf("empty add must error, got: %v", err)
	}
}

func TestAccountPreset(t *testing.T) {
	cfg, err := Load(write(t, `
[accounts.gmail]
folder = "gmail"
preset = "gmail"
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Accounts["gmail"].Preset != "gmail" {
		t.Fatalf("preset = %q", cfg.Accounts["gmail"].Preset)
	}
	if len(Presets["gmail"]["deleted"]) != 3 {
		t.Fatalf("gmail deleted candidates = %v", Presets["gmail"]["deleted"])
	}
}

func TestAccountUnknownPresetErrors(t *testing.T) {
	_, err := Load(write(t, `
[accounts.gmail]
preset = "exchange"
`))
	if err == nil || !strings.Contains(err.Error(), "exchange") {
		t.Fatalf("unknown preset must error naming it, got: %v", err)
	}
}

func TestAccountMoves(t *testing.T) {
	cfg, err := Load(write(t, `
[accounts.gmail]
folder = "gmail"

[accounts.gmail.moves]
archive = ["Archives", "Archive"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Accounts["gmail"].Moves["archive"]) != 2 {
		t.Fatalf("moves = %v", cfg.Accounts["gmail"].Moves)
	}
}

func TestAccountMovesInvalid(t *testing.T) {
	_, err := Load(write(t, "[accounts.gmail]\nfolder = \"gmail\"\n[accounts.gmail.moves]\narchive = []\n"))
	if err == nil || !strings.Contains(err.Error(), "moves.archive") {
		t.Fatalf("empty candidates must error, got: %v", err)
	}
	_, err = Load(write(t, "[accounts.gmail]\nfolder = \"gmail\"\n[accounts.gmail.moves]\narchive = ['Archives\"']\n"))
	if err == nil || !strings.Contains(err.Error(), "moves.archive") {
		t.Fatalf("a quoted candidate must error, got: %v", err)
	}
}

func TestEnumTags(t *testing.T) {
	for _, tc := range []struct {
		typ    reflect.Type
		field  string
		values []string
	}{
		{reflect.TypeOf(Notify{}), "Backend", []string{"command", "beeep"}},
		{reflect.TypeOf(Style{}), "Attrs", []string{"bold", "italic", "underline", "reverse"}},
	} {
		if got := enumOf(tc.typ, tc.field); !slices.Equal(got, tc.values) {
			t.Fatalf("%s.%s enum = %v, want %v", tc.typ.Name(), tc.field, got, tc.values)
		}
	}
	if enumOf(reflect.TypeOf(UI{}), "Keymap") != nil {
		t.Fatal("keymap enum must stay data-derived (the schemes map)")
	}
}

// TestLoadExportPaper pins the [export] paper knob: a4 by default
// (weasyprint's own default kept, so nothing changes for existing
// configs), letter overrides, and any other value is a load error.
func TestLoadExportPaper(t *testing.T) {
	if got := Default().Export.Paper; got != "a4" {
		t.Fatalf("default export paper = %q, want a4", got)
	}
	cfg, err := Load(write(t, "[export]\npaper = \"letter\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Export.Paper != "letter" {
		t.Fatalf("export paper = %q, want letter", cfg.Export.Paper)
	}
	if _, err := Load(write(t, "[export]\npaper = \"tabloid\"\n")); err == nil ||
		!strings.Contains(err.Error(), "export.paper") {
		t.Fatalf("unknown paper must error naming the key, got: %v", err)
	}
}

func TestResolvedThemeDoesNotAliasNormalAttrs(t *testing.T) {
	theme := Theme{Variants: map[string]StyleTable{
		"dark": {Normal: Style{Fg: "#aaaaaa", Attrs: []string{"bold"}}, Status: Style{}},
	}}
	resolved, _ := theme.Resolved(Palette{}, "dark")
	normal := resolved["normal"]
	normal.Attrs[0] = "mutated"
	if theme.Variants["dark"].Normal.Attrs[0] != "bold" {
		t.Fatal("resolved normal attrs alias source config")
	}
}

// TestAttachFolderLimits pins [attach-folder]: 10 files and 1 level by
// default, 0 turns a check off, a negative value is a load error.
func TestAttachFolderLimits(t *testing.T) {
	if d := Default().AttachFolder; d.MaxFiles != 10 || d.MaxDepth != 1 {
		t.Fatalf("defaults = %+v", d)
	}
	cfg, err := Load(write(t, "[attach-folder]\nmax-files = 0\nmax-depth = 3\n"))
	if err != nil || cfg.AttachFolder.MaxFiles != 0 || cfg.AttachFolder.MaxDepth != 3 {
		t.Fatalf("override = %+v, %v", cfg.AttachFolder, err)
	}
	for _, bad := range []string{"max-files = -1", "max-depth = -1"} {
		if _, err := Load(write(t, "[attach-folder]\n"+bad+"\n")); err == nil {
			t.Fatalf("%s must be a load error", bad)
		}
	}
}
