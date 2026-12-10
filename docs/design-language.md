# Niðavellir: the Skíðblaðnir design language

This document owns visual identity: color, shape, ornament, typography,
iconography, motion, the terminal theme and the dwarf catalogue's curation. The
[architecture](architecture.md) owns behavior and wins on any conflict. This
document owns the glyph and ink for each status sign (§5). The host renders their
[meaning and copy](../internal/api/status.go).

The name: *Vǫluspá* 37 places a hall of gold of Sindri's line on Niðavellir,
the "dark fields" — the same poem whose stanzas 10–16 supply the Dvergatal
([Vǫluspá, literal text](https://www.voluspa.org/literal/voluspa.htm)). A hall
of gold on dark fields is this app's entire visual thesis: warm metal accents
on near-black stone. The name appears in docs only; UI text stays literal
([product language](architecture.md#product-language)).

## 1. Philosophy

1. **A hall of gold on dark fields.** Near-black tonal stone carries everything;
   gold and gem color is rationed the way a hoard is — small, bright, and
   deliberate. Decoration never claims more area than information.
2. **Geometry first, ornament after.** The film-dwarven design rule: strong
   geometric structure is the foundation of dwarven material culture, and
   embellishment is applied to it afterward, never instead of it
   ([Culture on Call, WETA design](https://www.cultureoncall.com/the-magic-of-middle-earth-bringing-the-imaginary-to-life/)).
   A component must be complete and legible with every ornament deleted.
3. **The Narvi rule.** The Doors of Durin split one artifact: the dwarf Narvi
   made the doors; the elf Celebrimbor drew the flowing signs
   ([Tolkien Gateway](https://tolkiengateway.net/wiki/Doors_of_Durin)).
   Dwarf-owned chrome — frames, corners, borders, dividers, chips — is
   straight-edged and faceted. A curve is a marked guest, allowed only in
   glyphs of text faces. Rounded corners do not exist in this language; corners
   are cut.
4. **Engineering over magic.** The angular Key to Erebor was designed to
   suggest a race relying on engineering and mechanical skill rather than magic
   (same source). Visual honesty is the app's law and the aesthetic reinforces
   it. Sampled status is one sign, spelled out in the host's words where
   attention already rests. Freshness stays explicit. A running conversation may show elapsed time from the host’s recorded turn start. Glow and motion make no
   claim of work, ornament offers no action, and errors or destructive copy
   receive no decoration.
5. **Carved, not printed.** Surfaces are rock strata: elevation is a tonal
   step computed from one formula (§5), never a drop shadow. Ornament reads as
   cut into or out of the surface. Motion has mass: stone does not bounce (§12).
6. **One style per component, provenance for every motif.** Blending Viking art
   styles, faking runes onto Latin letters, or sourcing clip-art is exactly
   what separates kitsch from a considered style. Every motif in this language
   has a primary-source anchor in §2, matching the Dvergatal's curation bar
   (§18). A motif without provenance does not ship.

## 2. Provenance ledger

| Motif | Source | Role here |
| --- | --- | --- |
| Gold-on-dark ground | *Vǫluspá* 37, Sindri's hall on Niðavellir | Palette thesis |
| Gold-and-garnet cloisonné | Sutton Hoo shoulder-clasps ([British Museum](https://www.britishmuseum.org/collection/object/H_1939-1010-4)); the Staffordshire Hoard | Gem fill colors; gold-line-on-dark card grammar |
| Angular key/fret (meander) | Pictish stones, Class II–III edges ([overview](https://en.wikipedia.org/wiki/Pictish_stone)); Greek-key corner methods ([Edkins](https://www.theedkins.co.uk/jo/greekkey/corners.htm)) | The repeating border family (§7) |
| Chevron / V-motif banding | Art Deco and sharp geometry in film-dwarven design ([Culture on Call](https://www.cultureoncall.com/the-magic-of-middle-earth-bringing-the-imaginary-to-life/)); the chevron is this language's reading of it | Simplest member of the fret family; dividers |
| Faceted planar surfaces | Iron Hills armor, planar like a cut gemstone ([Nick Keller](https://www.nickkellerart.com/projects/1N6G82)) | Cut-corner shape grammar (§6) |
| Valknut, tricursal | Tängelgårda / Stora Hammars I stones, beside Odin figures ([Valknut](https://en.wikipedia.org/wiki/Valknut)) | Hlíðskjálf mark: Odin's seat overlooking all sessions |
| Ship under one square sail | Gotland picture stones, same corpus as the valknut row: the Viking-age slabs carry a ship under one large sail (such as Tjängvide I, from Alskog parish — [Gotlands Museum catalogue](https://www.gotlandicpicturestones.se/s/index/item/2052)); the sail itself is unbroken vertical lengths of cloth sewn together ([Viking Ship Museum, Roskilde](https://www.vikingeskibsmuseet.dk/en/professions/boatyard/experimental-archaeological-research/maritime-crafts/maritime-technology/wool-sailcloth)) | Launcher mark: hull, mast, yard, and the sail's three gores (§8) |
| Shield row along the gunwale | Gokstad ship, built c. 890 and buried c. 900: 32 round shields to each side, painted alternately yellow and black (Museum of the Viking Age: [archived page](https://web.archive.org/web/20260924045344/https://www.vikingtidsmuseet.no/english/the-collection/the-gokstad-ship/the-gokstad-ship.html), [current page](https://www.vikingtidsmuseet.no/english/viking-age/viking-ships/the-gokstad-ship.html)) | Launcher mark: the Garnet row at the sheer (§8). §6 overrides the round shape with its lozenge and §5 the alternating paint with one fill, so the row renders uniform |
| Ship vane | Söderala vane, gilt bronze, c. 1050: probably worn on a ship before its reuse as a church weathervane ([Söderala vane](https://en.wikipedia.org/wiki/S%C3%B6derala_vane)) | Launcher mark: the vane at the masthead, the mark's one asymmetry (§8) |
| Bind-runes on a shared stave | Runestone/coin monograms ([Bind rune](https://en.wikipedia.org/wiki/Bind_rune)) | Dwarf-seal maker's mark (§11) |
| Younger Futhark | Viking-age script, c. 800–1100, Unicode U+16A0–16FF ([Runic block](https://en.wikipedia.org/wiki/Runic_(Unicode_block))) | The only runes that appear, ornament-only (§8) |
| Diminuendo | Insular initial-to-text size decay, Kells/Lindisfarne (Nordenfalk 1947) | Typographic hierarchy rule (§9) |
| Masons' marks | Banker marks on medieval dressed stone, cut so the paymaster knew which mason had prepared stone paid by measure ([Mason's mark](https://en.wikipedia.org/wiki/Mason%27s_mark)) | Provider marks (§5): the mark says whose hand did the work, the label beside it whose account pays |

Rulings, decided once:

- **The border grammar is the angular fret/meander family.** Chevron and
  key-fret are one family and it owns all small chrome. Borre ring-chain keeps
  circles and curvilinear interlace weaves curves; below roughly 24dp of band
  height woven curves turn to mush, while frets have no curves to lose. Neither
  ships; either would need large single-use art and its own provenance review.
- **No zoomorphic terminals anywhere in chrome.** Beast-headed interlace
  (Borre/Urnes vocabulary) is illegible at chip scale and is the highest
  kitsch-risk motif.
- **Younger Futhark only.** Elder Futhark ends c. 800 and predates every
  Viking art style above; pairing it with this grammar is an anachronism. The
  16-rune Younger row is the set contemporary with the Dvergatal's poem.
- **No blackletter, ever.** Fraktur was decreed the official German "Volk"
  typeface in 1933 and served Nazi identity through 1941; the association is
  documented and disqualifying regardless of the family's angular kinship
  ([history](https://www.sitepoint.com/the-blackletter-typeface-a-long-and-colored-history/)).
- **No Tolkien scripts.** Cirth/Angerthas are Estate-protected invented
  scripts with an enforcement history (fan fonts pulled ~2014). Real Futhark
  is the legally clean, historically superior substitute.

## 3. Palette basis

Ink `#0C0D0F`, DeepSurface `#15171A`, RaisedSurface `#202329`, Bone `#F3F0E8`,
Muted `#AAA69D`, Gold `#D6A85F`, Ember `#E46C55`, Moss `#76B082` and Frost
`#78A9C6` are defined in `Theme.kt`. Ink sits above the ~`#050505` OLED
black-smear floor; DeepSurface and RaisedSurface fall on Material's
dark-elevation overlay curve from Ink (5% and ~9% white); the four accents fill
the 2–4 accent-hue budget a small app can carry. The Nord palette's
near-identical structure (dark ladder + cool accents) confirms this is the
established Nordic-terminal convention.

## 4. Voice

Labels, domain, error, and destructive copy stay literal. The dwarven voice
lives entirely in geometry, material, and type — never in wording. No "ye
olde" register, no rune-transliterated labels, no themed error messages.
Destructive and error copy names the tmux session and its machine. This section
governs product copy; public prose may quote, with attribution, the primary
sources the provenance ledger (§2) cites, and uses the canonical copy in the
[README](../README.md).

An agent's identity has two forms. Attribute lanes, chips and headings take the
mark form. Sentences and human CLI output take the words form. Product copy
names a provider with the lowercase command the owner types (`codex`,
`claude`, `agy`). Every identity names its provider,
by mark or by word, unless its profile has none; only the provider kind names
it twice. Only one owner per runtime composes a provider with a label, model or
word; every surface takes its forms from that owner.

| Kind | When | Mark form | Words form |
| --- | --- | --- | --- |
| configured | profile known | `✻ work 2` | `claude · work 2` |
| plain | profile known, no provider | `build` | `build` |
| unknown profile | codex or claude agent, profile not matched | `⬡ unknown` | `codex · account unknown` |
| unverified | agy agent without a verified account | `✦ unverified` | `agy · account unverified` |
| provider | a provider with no account: filters, item owners, a profile key its host does not list | `⬡ codex` | `codex` |
| model | a provider and a model (usage rows, turn authors) | `⬡ gpt-5.5` | `codex · gpt-5.5` |

The label slot names an account, so the two exceptional kinds say what is wrong
with the account, noun first, as `directory unavailable` does. Profile keys stay
in `--json` and `skid info`. See the [browser caption](architecture.md#browser)
and [phone session sheet](architecture.md#dashboard) for their identity fields.

Public prose (README, docs, AGENTS.md, the site, release notes) uses correct
capitalization, with product names as their owners spell them: Tailscale, macOS,
Android, Claude Code, Codex, tmux. CLI, installer and error output keep
lowercase. Skíðblaðnir is the proper name, always capitalized; skid, the everyday
name and the command, is always lowercase, even opening a sentence. Issue files
convert as they are touched. Public copy says nothing about the tools used to
write the code, either way; history, commit trailers and AGENTS.md stay as they
are. A comparison describes a different contract, never superiority, and names
each alternative graciously, its strengths first; it leads with that contract,
not with what alternatives also claim (provider independence, agent status,
recovery, the cross-machine CLI, no telemetry). Copy never overstates: Tailscale
needs an account and may relay traffic through its encrypted DERP servers; skid
hosts nothing and has no account.

## 5. Color

### Surfaces (stone strata)

Elevation is generated, not hand-picked: blend Ink toward white by the
Material dark-overlay percentage for the tier. Never animate through a tone
darker than Ink; never use `#000000` anywhere (OLED smear).

| Token | Hex | Tier |
| --- | --- | --- |
| Ink | `#0C0D0F` | 0dp; app background, terminal background |
| DeepSurface | `#15171A` | ~1dp; cards at rest, dialogs, sheets |
| RaisedSurface | `#202329` | ~4–6dp; raised card elements, chips ground |
| ForgeGlow | `#28231A` | 12dp blended toward Gold instead of white; the Forge sheet and the lit Forge seal (§8) — the app's only firelit surfaces |

### Text and accents

All ratios are WCAG 2.1 against Ink.

| Token | Hex | Ratio | Use |
| --- | --- | ---: | --- |
| Bone | `#F3F0E8` | 17.07 | Primary text |
| Muted | `#AAA69D` | 8.01 | Secondary text |
| Gold | `#D6A85F` | 8.91 | Primary accent; cursor; selected/armed states |
| Ember | `#E46C55` | 6.09 | Error; destructive; `HOT` |
| Moss | `#76B082` | 7.69 | ready, healthy, added lines and code strings |
| Frost | `#78A9C6` | 7.67 | working, informational, code and file names in prose |
| Bronze | `#CD7F32` | 6.18 | Warm material accent; no runtime-state meaning |

Status signs are one glyph each, in the Data face on the phone and the
operator's font in the browser.

| Sign | Glyph | Ink |
| --- | --- | --- |
| request | `?` U+003F, bold | Ember |
| error | `!` U+0021, bold | Ember |
| ready | `●` U+25CF | Moss |
| interrupted | `■` U+25A0 | Muted |
| menu | `≡` U+2261 | Muted |
| working | `▸` U+25B8 | Frost |
| idle | `·` U+00B7 | Muted |
| unknown | `—` U+2014 | Muted |
| terminal | `$` U+0024 | Muted |

The work line is two Frost strokes at the foot of a sign. It marks work
continuing under a request, error, interruption or menu. See
[status presentation](../internal/api/status.go).

Each [provider mark](#4-voice) stays out of the sign cell. The mark is one text
glyph and one terminal cell of East Asian width N with no emoji presentation.
It is followed by one U+0020 and shares no shape
with a sign above or the browser's chrome (§17). The signs `●` `■` `≡` `·` `—`
are width A, so the marks are the safer cells; the hexagon is open where `●`
and `■` are filled, and nothing else skid draws is a star. A mark takes its
span's role and has no ink of its own; colour belongs to state. Android draws
the marks as Unicode text through system font fallback, since the bundled
JetBrains Mono has none of them.

| Provider | Mark | Word | Provenance |
| --- | --- | --- | --- |
| `codex` | `⬡` U+2B21 | `codex` | The OpenAI blossom's sixfold symmetry, cut to one facet (§6) |
| `claude` | `✻` U+273B | `claude` | Claude Code's own: a spinner frame and its `✻ worked for …` turn line |
| `antigravity` | `✦` U+2726 | `agy` | Gemini's four-point sparkle; Antigravity is Google's agent |

Pressure history and detail rows keep Normal Moss · Warm Gold ·
Hot Ember · Unknown/missing Muted · Informational Frost. The collapsed pressure
rail is deliberately quieter: labels and `i/N` marks are Muted,
informational/normal values are Bone, and only Warm/Hot values and marks spend
Gold/Ember.

### Severity tones

Severity has exactly one owner (`noticeToneColor` in `Theme.kt`). Ember is not
a colour a surface may reach for; it is what one tone resolves to.

| Tone | Colour | Means |
| --- | --- | --- |
| Failure | Ember | An attempt failed, trust broke, or you are ending something |
| Degraded | Muted | Knowledge is absent or old; nothing is broken |
| Armed | Gold | A recovery is waiting on you |

Two rules follow, and both are load-bearing:

- **Staleness is absence.** Machine-freshness notices are Degraded. Stale
  cards keep their names, read `—` and disable actions. A host goes out often
  enough that using Ember for routine staleness would make the alarm the
  resting state.
- **Trust events are the loud ones.** A broken bearer or a changed identity is
  Failure even when that machine's inventory is perfectly current, because
  what failed is knowing who we are talking to.

Notice severity, sampled agent status and host pressure have separate semantic
colour owners; surfaces consume those owners rather than assigning raw colours.

### Gem fills (cloisonné)

Pigment-accurate gem colors fail as foreground on Ink (garnet `#830E0D`
1.88:1) but pass richly as filled grounds under Bone text — exactly how
garnet works in cloisonné: a dark stone in a bright metal cell. Fill-only,
never text/icon foreground:

| Token | Hex | Bone-on-fill ratio | Source |
| --- | --- | ---: | --- |
| Garnet | `#830E0D` | 9.07 | Almandine cloisonné red |
| Hematite | `#6D2114` | 9.82 | Iron-ore red-brown |
| BlueGlass | `#26619C` | 5.64 | Sutton Hoo boar-tusk glass |

the terminal uses a tint of ember behind a request and removed lines, and moss behind added lines. a diff still carries a sign on each changed line.

### Budget

Hard cap: four accent hue families in UI chrome (Gold+Bronze are one
family; Ember; Moss; Frost). New needs are met with fill-variants inside an
existing family. The terminal ANSI table (§10) is exempt: it emulates a fixed
external 8-hue protocol that git/ripgrep/pytest assume exists.

## 6. Shape grammar

- **Corners are cut, not rounded.** `CutCornerShape` everywhere a radius
  would exist. Facet unit: cards 10dp cut; chips and keys 4dp; sheets 12dp on
  the top corners only. All cuts are 45°.
- **One shape is allowed to disagree with itself.** `Cleft` keeps the 4dp
  chip facet on three corners and cuts 14dp on the fourth (top-start). It is
  the only asymmetric shape in the product and it is reserved to the commit
  button of a destructive confirmation, which is what makes it legible as
  meaning rather than as a mistake: detach and close must stay visibly
  different in greyscale, and §15 forbids the icon that would otherwise carry
  it. A second asymmetric shape would spend the distinction, so adding one
  reopens this clause.
- **Portrait frames are octagons.** A square with all corners cut at 29% of
  the side is an octagon; circles are elvish in this grammar. The exactly
  regular cut is (2−√2)/2 ≈ 29.29%; 29% is the shipped round number, which puts
  each vertex 0.16dp from its regular position on a 56dp frame and leaves the
  axis edges 2.4% longer than the diagonals (23.52dp against 22.97dp). Both are
  below the perceptual floor for a hairline outline, and not worth re-cutting
  every seal already struck. Whatever draws the octagon reads the same constant
  the clip does, so a frame and its clip can never disagree.
- **Status is a text glyph.** The card leads with its Data-face sign (§5),
  without a chip, border or fill. Ready's `●` is the unread marker. The hub
  decides when it clears.
- **Faceting replaces gradients.** Where a surface needs richness, split it
  into 2–3 flat planes differing by one elevation step — the faceted-gemstone
  armor rule — never a smooth gradient or soft shadow.
- **Strata edges.** A card may carry a single 1dp inner hairline in Gold at 25%
  opacity along its top edge — light catching the carved lip — and nothing
  else. No outer glows, no multi-edge strokes.
- The octagon is `CutCornerShape(29%)` on a square and the lozenge a rotated
  square; no geometry dependency ships.

## 7. Ornament system

The fret band — chevron bands, key patterns, step patterns — is the only
repeating ornament. Rules: monoline stroke, 45°/90° turns only; band height ≤
16dp; drawn in Muted or Gold at ≤ 40% opacity so it never competes with text;
corners resolve by the reversal-at-midpoint method, which requires an even
count of pattern units per side. It ships once: under the Forge sheet's title,
Gold 40%, whole units centred.

The fret, valknut and seal tables are frozen constants in `Ornament.kt`, and
the launcher is frozen in `res/`. They were computed once by
`scripts/gen-ornament` (last present at `12b1516`); a change is a hand edit or a
regeneration from git history. No gate checks legibility, mask envelope or
drift, so the invariants in §8 and §11 are checked by hand. Topology is never
computed on the phone, and no third-party knot code is vendored.

## 8. Iconography and runes

- **The Hlíðskjálf mark** is the tricursal valknut: three interlocked
  triangles, Borromean topology — the seat that overlooks every world —
  drawn as twelve frozen straight segments with its six crossings baked as
  breaks, three of them interior. Its stroke is 0.055 of the mark's size,
  never a fixed dp, because a fixed stroke is a larger share of a smaller mark
  and closes the crossings as the mark shrinks. Legibility is therefore a
  property of the geometry at every size: every strand (shortest 0.084) is at
  least one stroke long and every break (0.1997) at least two strokes wide. It
  leads `Dwarves` (24dp Gold), leads `Back to Dwarves` on the terminal's
  reconnect panel (18dp in the button's content colour, so it dims with the
  button) and marks the empty hall (48dp, Muted at 40%). One composable draws
  it. It never marks detach, which names what happens to the session, not
  where the button goes, and never the launcher.
- **The launcher mark** is Skíðblaðnir under sail, the ship that takes a fair
  wind once its sail is raised (*Gylfaginning* 43), not a dragon-prowed
  longship. Cut stems are integral to the hull polygon (separate hooks read as
  a face); a square sail in three gores; a Garnet shield row at the sheer; a
  masthead vane is the one asymmetry. Straight polygons on the 108-unit
  adaptive canvas, authored in the launcher resources and never traced. Its
  floor is stated in units because it has no stroke and a known size range:
  every gap and mass width is at least 3 units (2dp at the smallest 48dp
  launcher; tapering apexes exempt), and every point lies within 34 units of
  centre (the circular mask clips at 36; the yard's top corners sit at 33.97).
  The monochrome layer is its own drawable whose separations are geometric
  (the shields become notches cut into the sheer), because one flat tint
  erases colour. The foreground's 1.7-unit gap between shields is knowingly
  below the floor; colour (Gold under Garnet, 4.73:1) carries it. There is no
  `roundIcon` and no density mipmap; the label is `Skíðblaðnir`.
- **Runes are ornament, never text.** The dwarf seal's bind-rune (§11) is a
  *drawn* monogram, strokes merged on one shared stave per the historical
  construction — a merged bind-rune cannot be produced by placing sequential
  font glyphs. No rune font ships. Never transliterate labels, never
  rune-encode meaning a user must read.
- **The unstruck seal** is the create mark, on the Forge seal: a 56dp octagon
  around a bare stave crossed by one centred horizontal bar, and nothing else.
  It is honest: a dwarf is assigned after creation, so the client cannot draw
  the seal it is about to make, and the blank is the only true picture. It
  cannot read as a rune: no segment of the Younger Futhark table is
  horizontal, and since íss is the bare stave, the crossbar is the whole
  argument. Lit (some machine can act): ForgeGlow field, Gold frame and mark.
  Cold: DeepSurface field, Muted mark at §12's disabled content alpha; field
  and hue change, never opacity alone, and the flip does not animate. The cold
  mark's 2.13:1 over its field is intended for an inactive control. Strokes are
  fixed dp (frame 1.5, mark 3), so the control is not reused below about 40dp;
  its frame is stroked unclipped because no mineral ground hides a clipped
  half. Icon-only, described `New dwarf`.
- **No horned helmets, drinking horns, axes, or hammer clip-art.** The horned
  helmet is a 19th-century invention with zero archaeological support; the
  rest is tourist-shop register. The create action takes no hammer either:
  provenance is not the objection — Skíðblaðnir and Mjölnir come from one
  wager (*Skáldskaparmál* 35) — but Skíðblaðnir loses that wager, Mjölnir
  marks the wielder rather than the smith, and the silhouette dies at 24dp
  monoline. The register is the objection.

## 9. Typography

Two bundled faces, both SIL OFL 1.1 (`res/font/`), plus the system face.
Every face guarantees ð/þ.

| Role | Face | Use | Never |
| --- | --- | --- | --- |
| Display | Big Shoulders (condensed industrial gothic; caps, +4% tracking, weight 600–700) | Wordmark `SKÍÐBLAÐNIR`, screen titles, dwarf signatures on cards | Body copy, sentences |
| UI body | System Roboto (quiet, zero bytes, Android-native) | All running text, labels, buttons, errors | Display duty above `titleLarge` |
| Data | JetBrains Mono | Status lines, freshness, cwd paths, session IDs, key-deck labels, pressure numerals — every machine fact | Prose |

The Display role's caps direction applies only where the source is caps, such
as the wordmark and applicable headings. Dwarf signatures preserve exact
catalogue casing; group labels keep their authored case in body or data type.

- The choice *against* Cinzel/Trajan-likes is deliberate: lapidary Roman caps
  are the fantasy-app default and read imperial Rome, not the forge. Big
  Shoulders' flat terminals and condensed verticals read stamped metal and
  echo the fret grammar. The choice against decorative "Viking" faces is
  licensing and register (§2).
- **Machine facts speak mono.** The dashboard borrows the terminal's own
  voice for everything tmux/proc reported — a quiet, honest bridge between
  the two surfaces.
- **Work-first hierarchy.** The card gives highest contrast and size to the
  Data-face tmux name. The status sign sits beside the quieter Display-face
  dwarf signature, with the host's words in needs input. Conditional notices
  and the objective follow, then profile, host and directory (Data, ≥11sp).
  Status words and full dwarf names may wrap.
- Berkeley Mono is explicitly unusable (its standard tiers exclude terminal
  apps). Norse by Joël Carrouché is unusable (embedding rights ambiguous).

## 10. Terminal theme

`terminal.js` uses a derived ANSI table: **bright slots are the four brand
accents verbatim** (bold=bright is the emphasis signal git/pytest/ripgrep rely
on — the reason Nord's bright=base collapse is rejected); **base slots are the
same hues systematically darkened** (S−6pp, L≈44%, with red/blue/magenta lifted
to L52/50/54 because those hues fail 4.5:1 on true near-black at the flat
recipe); magenta and cyan are hues that exist only here — git's
`--color-moved` load-bears them. All base slots ≥ 4.5:1 and all brights ≥ 6:1
against Ink. `brightBlack` is intentionally recessive and `black` is the
DeepSurface fill slot.

- `cursor` (Gold), `cursorAccent` (Ink), `selectionBackground` (Bone 30%) and
  `overviewRulerBorder` (Muted) must be set explicitly: xterm.js falls back to
  hardcoded `#ffffff`/`#000000` for them, not to the theme's own colors.
  `selectionForeground` stays unset so glyph SGR colors stay visible when
  selected.
- `extendedAnsi` remaps the 24-step grayscale (232–255) as a linear Ink→Bone
  interpolation, so 256-color tools (bat, delta, rich-based TUIs) stay
  on-palette. xterm consumes `extendedAnsi` as one contiguous array anchored at
  index 16, so it ships as a sparse 240-slot array with entries only at offsets
  216–239; the 6×6×6 cube stays library default.
- `minimumContrastRatio: 3` is a safety net for arbitrary truecolor agent
  output; the designed table already exceeds it, so it never mutates designed
  colors. xterm.js halves the requirement for SGR-dim cells by design.
- `fontFamily` is the vendored JetBrains Mono.
- WCAG's formula has a documented bias near black (APCA critique), so these
  ratios are floors, not proof of comfort; spot-check on a physical panel.

## 11. Dwarf seals (procedural portraits)

A seal is a pure function of `character.key`: the octagonal frame (§6), a
mineral field, a bind-rune maker's mark and angular figure geometry. No colour
travels on the wire. With `h = SHA-256(UTF-8(key))` as unsigned bytes:

- Mineral `h[0] mod 8` (one of 8 fill-only tones: Garnet, Hematite, BlueGlass
  and 5 desaturated stones);
- Rune count `2 + (h[4] and 1)`; runes the first distinct `h[5+i] mod 16` for
  `i` in 0..7, stopping at the count (a shorter list is defined, not an error);
- Beard teeth `3 + h[8] mod 4`; beard depth `h[9] mod 4`;
- Facet mask `h[12]` (bit `e` gilds octagon edge `e`);
- Metal Gold when `h[14]` is odd, else Bronze.

Changing a slice re-rolls every visible identity: a design event, never a
tweak. Check values (mineral, runes, teeth, depth, mask, metal):
`norse.modsognir` 6, [12, 9], 6, 1, 229, Bronze; `norse.durinn` 4, [9, 10], 3,
0, 24, Bronze; `tolkien.gimli` 4, [5, 10], 3, 0, 239, Gold. Over the 101
catalogue entries every seal is distinct and (mineral, runes) alone never
collides; nothing checks a new entry.

Draw order is frozen: mineral, two facet planes, beard, the bind-rune on one
shared stave, the frame (grey, then Gold on masked edges), the Bone initial. A
card's seal is 36dp, clipped to the octagon; the initial is fixed decorative
lettering (12dp glyph, 16dp line, 6dp inset) while the neighbouring name
scales. Seals at 36dp are not individually distinguishable: recognition is
seal plus names. A seal has no state, cache or meaning; the name beside it is
the text. No raster portrait, manifest or rights claim ships.

## 12. Motion and interaction states

- **Stone has mass.** Nothing overshoots; nothing wobbles. Effects motion
  (color, opacity, state layers) uses `tween(100ms, EasingStandard)`.
- **State layers.** Pressed is Bone at 10% over the component's surface.
  Disabled is 38% content / 12% container, plus one non-opacity cue (drop the
  chip hairline; desaturate the seal).
- **The press flash is angular.** The circular ripple is off-grammar. One
  shared `IndicationNodeFactory` flashes an inset copy of the component's own
  cut-corner outline at the pressed alpha, used everywhere skid draws its own
  control. Material buttons, text fields and filter chips keep their platform
  ripple.
- **status.** the work sign stays still. while the worker is reachable the conversation clock advances once per second. after five seconds of silence it shows the age of the last reply.
- **The forge breathes once.** Exactly one ambient decorative animation is
  budgeted in the whole app: the Forge sheet warms from DeepSurface to
  ForgeGlow over 400ms when opened. Everything else moves only when state
  moves.

## 13. Component register

- **Session card**: DeepSurface, 10dp cut corners, Gold lip hairline at 25%,
  36dp seal. Its verbs sit behind a drawn three-stud overflow whose menu is
  RaisedSurface, card cut, shadowless, with Ember destructive rows after a
  hairline rule.
- **Status line.** The 12sp Data-face sign is unboxed. In needs input the
  host's label follows in bold and in the sign's ink, with the Muted detail.
  A local plain terminal reads `$` and its command. The session sheet includes
  the evidence qualifier.
- **View strip**: each tab is a 48dp-minimum target centring a 32dp-minimum
  field; selected is RaisedSurface with a 1dp Gold border and Gold text,
  inactive is transparent with Bone text, both in the same weight so selection
  never changes width. The `needs input` tab reserves one cell for its sign,
  including when the queue is empty.
- **Refresh line**: transient feedback spends no resting space, so the refresh
  mark is an active-only 2dp Gold line with butt ends, inset 12dp at the
  collection's top edge, with no track, surface, elevation, glow, ornament or
  reserved height: determinate while pulling, indeterminate while the pulled read
  runs, and a complete static band when motion is off. It
  is less conspicuous than Material's circle, an accepted cost.
- **The Forge sheet**: ForgeGlow surface, 12dp top cuts, the fret band under
  the Display-face title `Create dwarf`, mono cwd field. Error text is plain
  Ember body — no ornament near errors (§1.4).
- **Terminal rail**: the terminal's only top chrome. One DeepSurface stratum
  carried under the status bar, one row of at least 48dp: Gold body-face
  `Detach`, then the Data-face tmux name over a Muted `place · presence` line
  (Ember only for frozen input) and a trailing Gold `⋯`, all one disclosure
  control. No chips, hairlines or ornament; the tonal step alone separates it
  from the terminal.
- **Session sheet**: the standard 12dp top-cut DeepSurface sheet. Data-face
  facts, then the session card menu's rows; the two closures are Ember text
  without ornament and commit only through the Cleft confirmation.
- **Terminal key deck**: RaisedSurface bezel, keys 4dp cut, mono labels, equal
  48dp-minimum cells with 2dp grid gaps. An armed modifier uses Gold 18% fill
  and a Gold label. A RaisedSurface band continues the bezel through the
  navigation-bar or keyboard inset; the terminal between rail and deck is Ink.
- **Pressure rail**: RaisedSurface card, 10dp cuts, one split-colour header,
  one horizontally scrolling non-wrapping flat Data-face metric row, then the
  categorical history band with no title. The machine name is Bone; the
  header state is Muted for normal, unknown, stale and unavailable, Gold for
  reading and warm, Ember for hot; recovering takes its level's colour.
  Metrics have no fill, border, shape, separator, or nested action; the whole
  rail is one disclosure control. The history band is frozen: 16dp tall, 5dp top
  pad, bar heights normal .25, warm .58, hot 1, unknown .42. The details sheet
  keeps the 12dp top-cut sheet and panel language, with no second band.

## 14. Accessibility floor

48dp targets and 8dp spacing where the architecture demands; the terminal key
deck's dense aligned grid uses its 2dp gaps without shrinking targets;
`minimumInteractiveComponentSize()` where a drawn control is smaller. Text ≥
11sp. Every text/surface pair in this document ≥ 4.5:1 except the two declared
fill/de-emphasis slots (ANSI black, brightBlack), which never carry prose, and
the cold Forge seal (§8). Reduced-motion fallbacks per §12. Ornament is always
`contentDescription`-silent decoration.

the browser's derived roles and fills keep that floor. its plain path uses the
operator's terminal palette and the roles in [§17](#17-terminal-browser).

The phone has no screen-reader support (owner cut). It ships no curated
narration, custom actions, roles, headings, live regions, traversal order,
state descriptions or terminal wheel actions; TalkBack gets only Compose's
merged visible text. xterm's `screenReaderMode` stays on only because it
selects the IME input path the phone relies on; with it off, Gboard lost the
first letter after the keyboard opened in 4 of 72 emulator runs. Labels carry
no bidi isolates, so an RTL machine, group or folder name may reorder
neighbouring punctuation; paths keep their explicit left-to-right direction.
Drawn controls with no text keep a `contentDescription`: the overflow studs and
the Forge seal.

## 15. The forbidden list

Never: rounded corners; circular ripples on skid-drawn controls; drop shadows;
smooth decorative gradients; `#000000`; zoomorphic chrome; Elder Futhark;
rune-transliterated UI text; blackletter; Tolkien scripts;
horned-helmet/axe/horn/hammer clip-art (§8); Cinzel-register imperial caps; more than one ambient
animation; ornament on error or destructive surfaces; unlicensed or GPL knot
code; fonts outside §9's table without a license entry here.

## 16. Asset licenses

| Asset | License | Status |
| --- | --- | --- |
| Big Shoulders, JetBrains Mono | SIL OFL 1.1 | Bundled; the APK carries their license texts in `assets/licenses/`, as the OFL requires |
| jdenticon (channel-slicing model) | MIT (LICENSE verified) | Model only; own implementation (§11) |
| Berkeley Mono, Norse (Carrouché), Cirth fonts, Book of Kells facsimile imagery, WETA/film artwork | Restricted or unusable | Never embed |

## 17. Terminal browser

the browser draws in its compositor pane, with the layout in
[architecture](architecture.md#browser). it queries default foreground and
background and primary device attributes once at startup. no query or styling
under `NO_COLOR`. otherwise it settles on the attributes reply or after one
second. the full path needs truecolor, both colours before that reply and
default ink with at least 4.5:1 contrast on both fills. all other cases use plain.

raise mixes seven percent default ink into the ground. it fills the cursor row,
open folds, the current view label, the composer and the author’s message strips. forge mixes ten percent gold into the ground for the active tab and new-session fold. a ground darker than its ink uses the dark pigments below.
quiet takes the first one-percent step from raise toward ink with 4.5:1 contrast
on both fills and at least half the default ink's contrast on raise. adjust
each pigment toward white on dark ground, black on light ground, in one-percent
steps until it clears both fills.

| role | carries | dark | light | plain |
| --- | --- | --- | --- | --- |
| ink | names, labels, notices, focused input; the band's names, numbers, heavy line, stems and an exhausted general window's countdown; the usage page's amounts, heavy line, stems, `used up`, banked count, marked reset and ledger values | default | default | default |
| quiet | group, profile, model, place, a tab’s number, rules, hint and field labels, unassigned, `▏`, `▐` while the rail has the keys, the search `/` in the list and its count; the band's heads, countdowns, light line, unknown `—`, and faded names and windows; the usage page's row labels, identity, light line, `╌`, countdowns, clocks, ages under an hour and the marks `—`, `no price`, `your price`, `partial`, `not kept` and `reading…` | derived | derived | faint |
| faint | step bodies, notes, context and comments | derived | derived | faint |
| muted | other status and client notes | quiet | quiet | `#AAA69D` |
| gold | `▌`, `▐` and the dividers while the session has the keys, current view chevrons, focused chooser, a field's candidate, the search `/` while the box has the keys, the band's Fable underline and chomper, the usage page's `›` | `#D6A85F` | `#8A6416` | bright yellow |
| ember | request or error, failed outcome, question; the ledger's `no answer` and `not counted` | `#E46C55` | `#B23B24` | bright red |
| moss | ready, additions, strings | `#76B082` | `#3B7448` | `#76B082` |
| frost | starting and working, the work line, code and file names | `#78A9C6` | `#2C6688` | `#78A9C6` |
| bronze | wordmark block | `#CD7F32` | `#94561A` | reverse video |

roles belong to text spans. a span's underline takes a role of its own. when
that role has no pigment, as with ink and with quiet on the plain path, the
underline takes the text colour. every span and the padding carry the fill of
their line. bold identifies the cursor's name, names that need input, the
current view, headings, keys, titles, the focused field, the question and the
selected row's profile in the usage band. client notes are italic and stale
names are quiet.
a sign takes its ink from §5, with `?` and `!` bold. the work line is a
double frost underline on the sign's cell. the Fable underline is single or
dotted beneath the weekly gauge's cells, gold while current and quiet when
faded. the control under the pointer carries a single underline in its text's
colour.
the cursor's lip in column 1 is gold `▌` while the browser has the keys and
quiet `▏` while the session has them. every fold line carries gold `▌`, but
on the usage page only the cursor's block or row carries it and the raise.
every browser row reserves a lip, a sign or attention cell, one blank and a
disclosure cell. names and fold text begin in column 5 at the root. children
indent two cells per level. immediately before its name, a parent shows a
muted `▸` when collapsed and `▾` when expanded. leaves reserve that cell.
space and the arrow reveal children inline. while any tab exists, a column of a blank and one
quiet digit follows the name lane, so a tabbed session's number lines up with
the others. for duplicate sessions use the active number when applicable, otherwise the first. an untabbed row leaves the digit blank. the caption names an
exceptional host or group and known direct children hidden by the current
view. the parent editor reviews the chosen name and host, or `top-level`, with
enough lines to distinguish choices in the rail. optional usage sits below
the body. full-width status precedes the ruled selection caption and key
hints. hints use ink and quiet. a successful close removes the row and
proposal together. visible saves and intentional detach leave status quiet.
invisible effects earn a truthful receipt for 1.5 seconds or until the next
deliberate command. `f2 issues` opens current failures and available recovery
actions.
on phone, close details fits the existing bar and leaves the terminal and ime
in place. choosing a passage destination returns typing to its original field.
the search box puts `/` in column 2 and its words in column 5: gold `/` and
bold words while the box has the keys, quiet `/` and plain words in the list.
its count is quiet.

`▐` marks the shown row before the rail's blank last column. the browser draws
the dividers. on the full path they are gold when the stage has the keys and
quiet when the rail has them, and quiet replaces default foreground ink on the
side without the keys: tmux quiets the stage, and the browser gives the rail's
default-ink spans the quiet role, keeping their bold and leaving coloured spans
and the right sidebar as they are. on the plain path the dividers are bright
yellow when the stage has the keys and default ink otherwise, and both sides
keep their usual ink. before the colours are read the dividers are default
ink. under `NO_COLOR` the lip's shape, `▐`, the terminal cursor and the hints
carry the state.

the tab bar stays one row high. rounded upper corners and the raised
surface group each number, session name and padded `×` into a tab. the
active tab has heavy corners, a bold number and the forge fill. its edges
and number turn gold while the session has the keys. agent status signs
and stale indicators sit before the name. shell tabs omit `$`. the name
is bold while its session needs input and quiet when unavailable.
in a narrow window the bar shortens names and keeps a compact `×` beside
each number. `▌` marks the active compact tab. corners and the compact mark
remain legible in plain text. the label and close button have separate
hover targets. see the [browser layout](architecture.md#browser).

the right sidebar is 32 cells, with a blank, the sign cell, a blank, 28 cells
of text and a blank. the branch and the three section headings are bold. ink
marks local work and sharers' names. pushed subjects and file codes are quiet.
conflict codes and counts are bold ember. each sharer's sign keeps its rail
colour. the uncommitted heading and file rows align signed additions in moss
and deletions in ember, with quiet zeros. a deleted name is struck through.
terminals and chats use the same sidebar. the editor folder and the
bottom action are underlined. the pointer underlines a control as in the list,
and a press raises the pressed control until release or a drag off its row.
the sidebar keeps its ink while the stage has the keys. under `NO_COLOR`
position and signs carry the same layout.

the chat's held selections sit below its family rows, with an exact count,
up to five excerpts and an overflow line. a focused row keeps its mark in
monochrome and survives after the other excerpts yield. without a sidebar,
the focused selection panel uses the stage's right edge.

press `ctrl-]` in a session to highlight the work pane when another usable
region is visible. tab and shift+tab move the highlight through the visible
browser, work pane, sidebar and tab bar. use up/down on browser rows or
sidebar actions and left/right on tabs. the solid gold divider leans into
its focused region. a separate `›` or double underline marks the action.
where a compact tab has no cell to spare, the solid mark and its number
appear in the hint row. the active tab
keeps its heavy corners or compact mark while another tab has keyboard focus.

the last row names the immediate action, such as `enter to type` or
`enter to push`, before secondary shortcuts. esc returns to the pane that
yielded. a changed action loses its mark until an arrow selects it again.
the status row retains questions and action results. a cold destination shows
`opening <name> · input paused` and reports `early input ignored` if keys
arrived before its first interactive frame.

a quiet `↑ parent` and a name in ink sit above the branch when the shown
session has a reachable parent. direct children follow checkout sharing.
each child's name and status sign align with the sharers. a remote relative's
quiet host label survives a clipped name. an unavailable child reads
`last seen`. partial coverage qualifies the heading with `observed`.
up to three names fit the expanded list. the count reveals the branch
in the session tree while the shown session stays in place. in the wide
managed reader, `←` returns to the preceding reader and `↑` opens the parent.

empty sections leave no heading. the main line and the action occupy the last
two rows. blank space goes between the folder block and the sections that
rise from the main line. shorter windows fold children to a single row, compress
sharing and give up working
detail before losing the folder, headings or action. the bottom row also
carries the action's progress and outcome.

Copy is lowercase and literal. Preserve the host's words for status and the
shared desktop outcome words. Browser copy names the session and listing host,
reports only what was sampled or completed, and names the refused action and
reason. Label ellipses mean a pending confirmation before sending. An empty
draft value reads `—` and an empty directory `~`; a key has one label at every
width. the list labels `shift+enter` as `new tab`, `t` as `close tab` with its active number,
and `option+1–9` as `go to tab`.
Fit within 78 cells or wrap whole. A narrower window wraps outcomes and cuts
other lines to its width. Words and signs survive stripping every style. The
work line, the Fable underline, the pointer's underline and usage readings'
staleness are style-only.
The caption can repeat `work continues` for the cursor row, and the
Fable column keeps Fable's number. See [signs and provider marks](#5-color).
The browser has no boxes, fret or runes. Its one motion is the usage
band's reveal, a gold chomper that crosses each weekly gauge's spent part once
when `u` shows the band. This exception applies to §1.4, §1.6, §12, §14, §15
and gold's row. See the [usage band](architecture.md#desktop-usage).

the usage page draws every allowance window as one row: a label cell (`5h`,
`7d`; blank without a length), the gauge track, the amount (`62%`, `—`
unknown, a bare amount, `disabled`), the countdown and the clock (`17:23`
today, `mon 19:10` within a week, `jan 2` later). every gauge on the page
starts in one column. the track is the band's, its stem `┷ ┵ ┴` where the
window's time left falls; quiet dashed `╌` cells run from what the week can
fund to what fable has left, beside a `28% usable` note. from 62 cells a row
is an indent of 2, a label of 6, 24 gauge cells, a 5-cell amount, the
countdown and the clock; narrower, the clock goes first, then the indent,
and the label and gauge shrink. a passed refill reads its age, or `passed`
below 62 cells, and quiets its row. an account states one age, at the right
edge of the name line within 78 cells: quiet under an hour and only from 62
cells, muted italic from an hour; a line names its own age only when staler.
the spend ledger reads label, bar, tokens and cost under bold heads, the bar
a share of the section's largest cost in half cells. from 68 cells the label
is 22 cells; narrower, it takes what the value leaves and ends in `…` when
cut. a caveat
is said once, a faint note under the ledger and a mark on each row it
touches: `≈` a cost partly estimated from token counts, `no price` records
without a cost, `—` no records, `your price` or `your price on 2 of 3` a
custom price, `partial` and `not kept` a day retention cut, `reading…` a
machine not yet answered. ember `no answer` marks a machine that failed and
`not counted` one that answered for another range. two words never stand in
for each other: `refill` is the scheduled event, `banked reset` the credit.

the new-session fold has six rows. machine, profile, interface, directory
and group each have a row. parent, name and extra dirs share the last row
until one has the keys. labels and alternate candidates are quiet, values
use ink, typed text is bold, and gold bold chevrons mark the pick. a strip
shows all choices when they fit, otherwise starts at the pick and fits as
many as the row allows. a drawer below 40 cells shows one pick, with no
spaces inside its chevrons. the value starts 12 cells into the form, or 11
in the drawer. when the pick starts the strip, its chevron starts 10 cells in.
a focused path keeps its tail. an unavailable reason follows its selection
and is repeated in status when creation is refused. the caption names the
destination and status carries `starting…`. the first hint is `enter create`.

### managed conversation

a transcript prompt sits on raise and carries `›`. the owner has a gold mark when known. the [ledger](managed-history.md) uses one measure of up to 100 cells for headings, figures and prose. a work row reads sign, verb, object, right-aligned figure. its opened body starts four cells in. running work, failures and requests remain visible at every depth. the transcript cursor is a gold `▌` only while history has the keys. requests lead with an ember `?` and use an 11% ember tint. added and deleted lines use 17% moss and ember respectively. draw each optional surface only if its ink and roles clear 4.5:1. faint is the first one-percent step from raise toward ink with that contrast on raise, forge and the request surface. a terminal with modest contrast can give quiet and faint the same value.

the [composer](managed-composer.md) sits on raise. gold is a line, not a surface. a rail runs down the draft, and a 24-row stage earns a quiet lip. a steady terminal bar marks the insertion point while the editor has the keys. the address row names changing verbs and the verified model and effort. the keys row names the editor's fixed bindings. the account stays in the heading.

the live row shows the step, elapsed time when known, and the available stop key. its clock and the usage band’s reveal are the terminal’s two moving readings. neither moves the transcript.

### passage review

the selected words are the visual anchor. use gold and inverse video for the
active selection and stable gutter numbers for older marks. place an answer
beside its passage when both fit and below it on narrower screens. an incoming
answer leaves focus and the draft caret where the reader put them. a new blocking request may take focus from an empty composer in the visible conversation.

name the payload and its destination at the action. show queue custody, the
actual receiving turn, a refusal, or uncertainty in the language of the receipt.
back to passage returns to the frozen occurrence. live terminal returns to the
current screen. on android, back first dismisses the ime, then folds the aside,
then exits the reader.

## 18. Dvergatal curation

`internal/catalog/characters.csv` is itself the inventory: every entry carries
its key, display name, tradition, and source work and locus. These are the
admission rules behind it.

### Acceptance for good content

An entry is admissible only when a primary text names the individual and either
calls the individual a dwarf/Nibelung or places the individual in an explicitly
dwarven company. The source citation is the shortest stable work plus chapter,
scene, or stanza that proves that fact. A name is not admitted from a fan wiki,
adaptation-only list, generic race label, disputed attribution, or an inferred
translation.

The Old Norse set uses the named individuals in the `Dvergatal` of *Vǫluspá*
stanzas 10–16. The repeated `Eikinskjaldi` in stanzas 13 and 16 is one figure
and ships once. Lofarr ships once because stanza 14 places him at the end of
Dvalinn's dwarven kindred and stanza 16 names that lineage as Lofarr's. The
Tolkien set uses distinct textual characters from *The Hobbit*, *The Lord of
the Rings* Appendix A, *The Silmarillion*, and *The Children of Húrin*. Display
suffixes such as `of Erebor` and `Ironfoot` are curatorial disambiguators, not
additional figures. Tolkien's `Mîm` and Wagner's `Mime` are separate authored
characters and are retained under their separate works; neither is a
spelling-variant duplicate of the other.

The Germanic-operatic set is limited to named Nibelung dwarfs in Wagner's own
*Der Ring des Nibelungen* libretti: Alberich and Mime. Other Nibelungs are an
unnamed collective, and giants, humans, gods, dragons, and stage-only names are
excluded.

Keys use the catalogue's ASCII asset-safe grammar. Display names preserve a
single normalized source spelling or an explicit primary-text epithet and are
globally unique. `internal/catalog` embeds the file and panics at process start
on an invalid or duplicate key; nothing checks the file before release. The
other rules here (unique NFC display names, no `FairyTale` or `ModernMedia`
tradition, one primary-text locus per entry) are applied by review; no gate
re-checks them.

### Primary sources

- *Vǫluspá*, Codex Regius text, sts. 10–16. For a convenient transcription and
  translation see [Vǫluspá, literal text](https://www.voluspa.org/literal/voluspa.htm);
  the controlling scholarly editions are Ursula Dronke, *Poetic Edda II:
  Mythological Poems* (Oxford, 1997), and Edward Pettit, *The Poetic Edda: A
  Dual-Language Edition* (Oxford, 2023).
- J. R. R. Tolkien, *The Hobbit* (1937), ch. 1; *The Lord of the Rings*
  (1954–55), Appendix A III, “Durin's Folk”; *The Silmarillion* (1977), ed.
  Christopher Tolkien, chs. 16 and 20; and *The Children of Húrin* (2007), ch.
  11, “Of Mîm the Dwarf”. These are the primary authored texts, not adaptation
  guides.
- Richard Wagner, *Der Ring des Nibelungen* libretti (1848–74), *Das
  Rheingold*, Scene 3, and *Siegfried*, Act I. The [Naxos Siegfried
  libretto](https://www.naxos.com/libretti/660175.htm) is a convenient
  publisher-hosted text; the German libretto is authoritative for the
  character classification.

### Dedupe and exclusion record

- `Eikinskjaldi` appears twice in *Vǫluspá* but is one shipped Old Norse entry.
- `Lofarr` is named through the lineage clauses in stanzas 14 and 16 and is
  retained as the terminal member of the explicitly dwarven company.
- Diacritics are normalized, not multiplied into variants: each Old Norse
  source spelling appears once.
- Tolkien entries with names cognate with Old Norse names are separate authored
  characters only where the Tolkien text identifies a distinct individual;
  their display suffixes make the global display-name set unambiguous.
- `Mîm` and Wagner's `Mime` are separate characters in separate primary works;
  their source/locus and display forms remain distinct.
- No `FairyTale`, `ModernMedia`, generic Nibelung, unnamed dwarf, disputed dwarf,
  giant, dragon, human, god, elf, or invented catalogue filler is included.
