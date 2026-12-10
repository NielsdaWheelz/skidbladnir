# provider identity

implementation plan. delete this file when its last pr merges. the durable rules move into [design language](design-language.md) §2, §4, §5 and §17 and [architecture](architecture.md) §5. no code changes until this plan passes review.

it shows each agent's provider as one glyph and its account as a short word. the provider retype that once formed part ii is shelved: [untyped provider](issues/untyped-provider.md).

## decisions

owner decisions, from question replies on 2026-12-09:

| # | decision |
|---|---|
| o1 | marks: codex `⬡`, claude `✻`, antigravity `✦`. agy is the only google provider. |
| o2 | marks go in attribute lanes; nouns in sentences stay words. |
| o3 | the create fold's `(key)` suffix goes. |
| o4 | android renders marks as unicode text through system font fallback. |
| o5 | human cli output uses the words form from the same owner; keys stay in `--json` and `skid info`. |
| o6 | the hub refuses two profiles with the same provider and case-folded label. |
| o7 | ship the marks alone. the provider retype is shelved, because two reviews held its migration. |
| o8 | delete every test written for this work once it passes. |

agent defaults, which the owner approved on 2026-12-09 along with the content defaults below (`codex · account unknown`, the 9-cell label cap): d1 the antigravity word is `agy`. d2 the cursor row's caption always speaks the words form. d3 the android session sheet shows identity for local sessions too. d4 owner labels are lowercase account names. d5 a provider-less profile may not be labelled `terminal`, and no profile `unknown` or `unverified`.

## goal

every human-facing rendering of an agent's identity comes from one owner per runtime, in one of two forms. the provider spends one cell in lanes and one short word in sentences. no surface names the provider twice (the provider kind's `⬡ codex` excepted) or shows a profile key as a label.

non-goals: provider spelling on the wire and in stores ([untyped provider](issues/untyped-provider.md)); casing of provider nouns inside existing sentence copy (issue record below); public prose, which keeps `Codex`, `Claude Code`, `Antigravity` (§4); notifications, which carry neither; session names derived from profile keys (`LifecycleActions.kt:367`).

## concepts

- **provider**: closed set: codex, claude, antigravity. a profile may have none (a plain command profile).
- **label**: the profile's account name inside its provider, e.g. `work 2`. owner-authored in the hub yaml; defaults to the key.
- **identity**: what a surface shows for one agent or profile. a discriminated union:

| kind | when | mark form | words form |
|---|---|---|---|
| configured | profile known | `✻ work 2` | `claude · work 2` |
| plain | profile known, no provider | `build` | `build` |
| unknown profile | codex or claude agent, profile not matched | `⬡ unknown` | `codex · account unknown` |
| unverified | agy agent without a verified account | `✦ unverified` | `agy · account unverified` |
| provider | a provider with no account (filters, item owners) | `⬡ codex` | `codex` |
| model | a provider and a model, e.g. usage rows, turn authors | `⬡ gpt-5.5` | `codex · gpt-5.5` |

the label slot names an account, so the two exceptional kinds say what is wrong with the account, noun first, as `directory unavailable` does.

invariants:

- i1. every rendered identity names its provider, unless the profile has none.
- i2. (provider, case-folded label) is unique among profiles. clients never disambiguate.
- i3. a mark is one terminal cell (east asian width n, no emoji presentation), followed by one u+0020.
- i4. a mark takes the role or colour of its text. identity never has a hue of its own; colour belongs to state.
- i5. only the owner composes a provider with a label, model or word.

## content

the designer owns this section, the glyph table and the examples. content passes when, judged at 78 cells, on the handset and with every style stripped:

- every identity names its provider by shape or by word (i1, §17).
- a mark is a text glyph: one cell, east asian width n, no emoji presentation, no shape shared with a §5 sign or §17 chrome. it takes its span's role (i4).
- lanes take the mark form; sentences, the cli and the caption take the words form (o2). only the provider kind shows both.
- copy is literal and lowercase. a word is the command the owner types; a label is an account name; an exceptional state is words, never a sign.
- every mark form fits the usage band's 11-cell name and the 16-cell lane cap.
- an error names the yaml path and the clash, plain (§1.4).

| provider | mark | word | provenance |
|---|---|---|---|
| codex | `⬡` u+2b21 white hexagon | `codex` | the openai blossom's sixfold symmetry, cut to one facet (§6) |
| claude | `✻` u+273b teardrop-spoked asterisk | `claude` | claude code's own: a spinner frame and the `✻ worked for …` turn line that `agentcontrol/claude_composer.go` already reads |
| antigravity | `✦` u+2726 black four pointed star | `agy` | gemini's four-point sparkle; agy is google's agent |

all three are east asian width n with no emoji presentation; the §5 signs `●` `■` `≡` `·` `—` are width a, so the marks are the safer cells. none shares a shape with a §5 sign or §17 chrome (`▌ ▏ ▐ ▸ ▾ ‹ › ⋯ ×`): the hexagon is open where `●` and `■` are filled, and nothing else skid draws is a star. marks sit in lanes, never in the sign cell, so column separates them too. the bundled jetbrains mono has none of the three (cmap read 2026-12-09); the phone draws them from system fallback (o4, a5).

ledger row for §2:

| motif | source | role here |
|---|---|---|
| masons' marks | banker marks on medieval dressed stone, cut so the paymaster knew which mason had prepared stone paid by measure ([Mason's mark](https://en.wikipedia.org/wiki/Mason%27s_mark)) | provider marks (§5): the mark says whose hand did the work, the word beside it whose account pays |

label guide for the hub yaml: name the account, never the provider, which the mark already says (`codex · work` would read `⬡ codex · work`). lowercase, at most 9 cells so the mark form fits the usage band's 11-cell name, digits spaced (`work 2`). `unknown` and `unverified` read as the states above, so the hub refuses them. fleet labels after the cut: `personal`, `work`, `work 2` for codex; `work`, `work 2` for claude; `personal` for agy.

legend: the cursor row's caption speaks its words form in quiet, after the status and before `subscriber unverified`, so place yields first. a hidden profile lane adds nothing further. `⬡ codex` and its kin teach the marks wherever providers are filtered. the android session sheet shows the words form for every agent session.

examples, measured in cells, all within 78. browser rows, group lane hidden:

```text
▌●  reviewer          ✻ work 2       skidbladnir/
 ·  scout             ⬡ unknown      dev-server:nexus/
 ■  notes             ✦ unverified   huawei:notes/
 $  build                            skidbladnir/
```

their captions:

```text
reviewer on macbook   ready   claude · work 2   in skidbladnir/
scout on dev-server   idle   codex · account unknown   in nexus/
notes on huawei   interrupted   agy · account unverified   in notes/
```

create strip, started at the pick; usage band names `⬡ personal` `⬡ work 2` `✻ work` `✦ personal`, 10 cells at most:

```text
profile   ‹ ✻ work ›   ✻ work 2   ✦ personal   terminal
```

cli and hub, as printed:

```text
profile: claude · work 2
profile key: claude-work2
started with: claude · work
huawei · agy · personal · native · agy enrollment is missing on this machine
skid apply: ConfigInvalid: profiles[4].label: same claude label as profiles[2]
skid apply: ConfigInvalid: profiles[6].label: reserved for the plain terminal
skid apply: ConfigInvalid: profiles[1].label: reserved for an account state
```

## hub contract

`internal/hostconfig/config.go` `validateProfiles`:

- refuse a profile whose `(provider, cases.Fold(label))` repeats an earlier one at `j`: `profiles[i].label: same <word> label as profiles[j]`, or `same label as profiles[j]` without a provider. both paths, so the owner finds both lines; "same" is folded, and the guide's lowercase keeps that unsurprising.
- refuse a provider-less profile whose folded label is `terminal`, since it would read as the plain terminal choice: `profiles[i].label: reserved for the plain terminal`.
- refuse any profile whose folded label is `unknown` or `unverified`, since `⬡ unknown` would read as the unknown state: `profiles[i].label: reserved for an account state`.
- when the label defaulted from the key, each refusal names `profiles[i].name`, the yaml path that carries it.
- the existing blank-label refusal reads the label as it prints (`displaytext.SingleLine`), so a label of only format characters, which would leave the account slot blank, is refused too.
- `DefaultYAML`'s example label becomes `work`. `render.go`'s agy row gets label `personal`.

[architecture](architecture.md) §5 says the label names the profile's account and skid shows the provider beside it.

wire: inventory `agent.label` is present exactly when `agent.profile` is. `fleetclient` and android row validation enforce it; as with every row error today, a violation fences that machine. `fleetclient/context.go:74`'s `Label = Profile` fallback goes. the gateway's usage-history `accounts[].label` becomes the plain profile label, not `Label (key)`.

## owners

go: `internal/fleetview/identity.go`. pure; no i/o, no state.

```go
type Identity struct{ /* unexported union */ }

func Configured(provider, label string) Identity // provider "" = plain
func Agent(provider, profile, label string) Identity // inventory agent: unknown or unverified when profile is ""
func Provider(provider string) Identity
func Model(provider, model string) Identity

func (Identity) Mark() string  // lanes, chips, headings
func (Identity) Words() string // sentences, cli, caption, search
```

the owner parses the wire string case-insensitively into its own unexported closed type, the one place display reads the spelling: lowercase already reaches clients from python descriptors (`_conversations.py:201`) and `writer_claim` rows. an unrecognised string yields the plain kind. inventory agents with unknown providers are already refused upstream (`fleetclient/response.go:175,195`). if the retype ever lands, `api.Provider` replaces the parse.

kotlin: `AgentIdentity.kt`, a sealed interface with the same six kinds and `mark()`, `words()`. it replaces `agentLabel` in `ProductModel.kt`.

## surfaces

each row lists a file and what changes. a for attribute (mark form), b for sentence (words form).

desktop and cli:

| file | change |
|---|---|
| `sessionui/layout.go` | `rowCells` profile lane a; `measureExtent` measures `Mark()` widths; the `agy · account unverified` extent special case goes; caption appends `Words()` (d2) |
| `sessionui/navigation.go:380` | search haystack uses `Words()`, so `claude` finds claude rows |
| `sessionui/create_form.go` | `profileChoice` a; key `terminal`'s ` · agent` suffix goes (d5 makes it unreachable) |
| `sessionui/create_defaults.go` | `newThreadProfileLabel` deleted; field and heading a |
| `sessionui/create_prompt.go`, `create_background.go` | profile mentions a in lanes, b in sentences |
| `sessionui/usage.go`, `usage_detail_view.go`, `usage_history.go` | `quotaName`'s label/key collision fallback deleted; the 11-cell truncation with `#n` stays; detail heading stops appending the provider; model rows `Model()` |
| `sessionui/passages_paint.go`, `passages_recipient.go`, `passage_entries.go`, `passages_native_commands.go`, `passages_child.go`, `passages_model.go` | heading identity a, no key fallback; `displayLabel` and `recipientFor`'s `(key)` deleted; switch chooser a; turn author `Model()`; command owner `Provider()`; child launch lines a |
| `sessionui/browser_saved_catalog.go`, `saved_history.go`, `create_worktrees.go`, `create_conversation_changes.go`, `workspace_trust.go` | profile mentions a or b by position |
| `fleetclient/context.go` | label fallback deleted |
| `agentcli/run.go` | `skid list` header `provider/profile` becomes `profile`; agent and pending rows print `Words()` (`claude · work 2`, `codex · account unknown`, `agy · account unverified`), terminals still `terminal`; unavailable line `huawei · agy · personal · native · <reason>`; `skid info` replaces `provider:` and `profile:` with `profile: <words>`, then `profile key: <key>` when a profile matched, and `started with:` prints words |
| `gateway/usage_history.go` | plain label |

android:

| file | change |
|---|---|
| `ProductModel.kt` | `agentLabel` deleted; callers use `AgentIdentity` |
| `SessionCard.kt`, `TerminalScreen.kt` | card fact a; sheet words for local and remote (d3) |
| `ForgeSheet.kt`, `ForgeConversationScreen.kt`, `NewThreadSettings.kt` | chips, subheading, summary a; `label (key)` deleted |
| `ForgeQuota.kt`, `ForgeQuotaScreen.kt`, `PassageReviewScreen.kt` | quota titles, receipts, confirm a; saved-composer header a; receipts and descriptions b |
| `ProviderSwitch.kt`, `AsidePanel.kt` | `label · key` deleted; a |
| `DashboardScreen.kt`, `DraftRecovery.kt`, `ArchivedThreadDraft.kt`, `ForgeWorktreeScreen.kt`, `WorkspaceTrust.kt` | key-only and provider-string pairs replaced: a |
| `UsageHistory.kt` | account menu a; provider filter `Provider()`; by-model rows `Model()` |
| `ReviewData.kt` | `accepted by <key>` etc. become b |

## prs

the prs split by runtime, so no file belongs to two of them.

1. **contract** (hub and docs): hostconfig uniqueness and reserved-label refusals, `render.go` label, gateway usage-history label, design-language amendments (§2 ledger, §4 lanes vs sentences, §5 mark table, §17 replaces "no … icons" with marks as text glyphs), architecture §5.
2. **desktop** (go clients): `fleetview/identity.go`, `fleetclient` row validation of profile⇔label, and every desktop and cli row above. net negative loc.
3. **android**: `AgentIdentity.kt`, android row validation of profile⇔label, and every android row above. net negative loc.
4. **dev-server** (other repo, after the release): `assets/skidbladnir/config.yaml` labels per the guide.

1–3 ship in one release, so main is not released between the first of them to merge and the last. ship order is clients then config. an old client with new labels would show `work` without its provider, which breaks i1. a new client with old labels shows `✻ Claude · Work`, which is ugly but correct. codex and claude labels come from the yaml, so they change only when the config does. the agy row's label comes from `render.go`, so it changes when dev-server pins the release and its `skid apply` re-renders: install the apk and every desktop before that pin.

## acceptance

- a1. browser: every agent row's lane reads `<mark> <label>`; lane width equals the widest mark form, capped at 16. the caption speaks the words form.
- a2. create strip, defaults editor and child launch fields show mark forms; no `(key)` anywhere.
- a3. usage band, usage detail, usage history, passage heading, switch chooser, saved-chat sources, draft launch status: mark form.
- a4. `skid list` and `skid info` print words forms; `skid info` names the key.
- a5. android: every row above, checked on the handset; `✻ ⬡ ✦` render, not tofu.
- a6. `skid apply` with two claude profiles labelled `Work` and `work` answers `ConfigInvalid` with the path-named error; the accepted settings stay.
- a7. `git grep` finds no `Label + " ("`, `" · " + key`, `strings.ToLower(…Provider)` used for display, or `agy · account unverified` outside the owners.
- a8. each mark is one cell in ghostty on macbook and desktop and in macOS terminal; columns stay aligned.

## tests

red: one go test drives the sessionui model over a fixture fleet with all six identity kinds and asserts the browser lane, caption, create strip, usage band and passage heading lines; one asserts `skid list`'s rows; one hostconfig case refuses a duplicate. android: one jvm test of `AgentIdentity`. green: implement. refactor to the rules. then delete all four (o8). live: the desktop browser on macbook and desktop against the real fleet, and the handset.

## open

- android system fallback for `✻ ⬡ ✦` on the owner's handset (a5).
- a label/profile mismatch on one row fences its whole machine, as every row error does today. per-row fencing would be a separate change.
- labels that read as another identity still pass the hub: [lookalike profile labels](issues/lookalike-profile-labels.md).

records to write when this ships: `docs/issues/provider-copy-casing.md` (sentences mix `Claude` and `claude`).
