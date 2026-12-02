# uncommitted line counts

implementation spec and delivery plan, 2026-12-01. the desktop should answer two questions at a glance. how much text changed in this checkout? which files account for it?

```text
 uncommitted 4         +42   −9
 M side_pane.go        +30   −7
 N theme.go            +12   −0
 D legacy.go            +0   −2
 M mark.png              binary
```

the heading counts four changed status records. its two numbers count lines across the whole checkout, including files below the fold. two sessions looking at the same worktree see the same facts at the same observation. green additions come first, red deletions second. measured zeros stay visible in quiet ink. [git's column order](https://git-scm.com/docs/git-diff#_other_diff_formats)

## why it varies today

on december 1, macbook v0.35.0 reported seven files and `+947 −0` for skidbladnir. dev-server v0.34.0 reported thirteen filenames in another checkout and supplied no counts. git measured `+68 −27` across twelve tracked text entries there. even with a capable host, the native sidebar hides zeros and the wide managed shelf draws paths alone. the host can also present a subtotal as exact when an unmeasured file falls inside its retained list. putting the same file beyond the list suppresses the total. [host](../../internal/checkout/sizes.go) · [native sidebar](../../internal/sessionui/side_pane.go) · [managed shelf](../../internal/sessionui/passages_paint.go)

## what the host measures

the session's gateway owns the comparison. use the full commit id from the status read, or the repository's empty tree before its first commit. compare that base with the working tree once for tracked changes, including staged changes still present on disk. add the separate untracked entries that the section reader would open. preserve git's status identity `{code, path, from?}` and its existing rename handling. the index can produce both a deletion and a new untracked entry at the same path. the section contains both. [status records](../../internal/checkout/git.go) · [file diff and empty tree](../../internal/checkout/diff.go) · [section diff](../../internal/checkout/section_diff.go)

| observation | file row | effect on the title |
| --- | --- | --- |
| text measured against its base | both signed counts, including zero | add each count once |
| confirmed zero text edits, including a pure text rename or mode change | `+0 −0` | measured zero |
| git reports a binary diff | `binary` | contributes no text lines |
| changed submodule pointer or special filesystem entry without a line diff | `submodule` or `special` | contributes no text lines |
| unresolved merge | `conflict`, with the existing conflict code | text extent unknown |
| size limit, timeout, unreadable file or ambiguous match | `unmeasured` | text extent unknown |

use git's nul-delimited numstat and the diff reader's comparison flags and attributes. classify conflicts and submodule pointers from status. git's binary marker takes precedence over a pure rename or mode change. match a rename by both paths. when git reports a delete and add for a heavily rewritten rename, combine the two uniquely attributable numeric fragments once. a missing numstat record can mean an empty patch after a staged edit was undone on disk. publish zero only when a complete comparison establishes that result. an unexplained record or a detected race makes the affected measurement unknown. status and diff are successive live reads.

count eligible untracked regular files and symlinks against `/dev/null` with the file reader's git semantics. this handles an unterminated last line, attributes such as `-diff`, and the link target text of a symlink. a no-index diff may exit 1 on success. retain the existing 1,048,576-byte limit for untracked regular files and the checkout's three-second deadline. a large untracked text file therefore says `unmeasured`. run one tracked pass, then bounded untracked reads on the host. retain results from completed comparisons if a later read runs out of time. a truncated or failed git comparison establishes no figures for that comparison. [git attributes](https://git-scm.com/docs/gitattributes#_generating_diff_text) · [checkout budget](../../internal/gateway/checkout.go)

classify **all** status records, including paths omitted by the 32-file limit, the 8,192-byte path budget or filename encoding. an exact total requires every record to have either a measured pair or a known reason why line counts do not apply, and every relevant diff record to be accounted for. a checkout containing only known binary files consequently has an exact text total of `+0 −0`. if any contribution is unknown, show `partial` when some contributions are established, otherwise `unavailable`. keep every proven row. a clean checkout has no uncommitted section.

## report and cutover

extend the existing checkout response. keep `added` and `removed` as a pair of optional, nonnegative integers on both the repository and its files. zero is a value. two fields describe coverage and the reason a particular row has no numeric pair.

| field | contract |
| --- | --- |
| `repository.lineCountCoverage` | `complete`, `partial` or `unavailable`. only `complete` carries the repository's numeric pair. |
| `files[].lineCountReason` | present for a row without a numeric pair. values are `binary`, `submodule`, `special`, `conflict` and `unmeasured`. |

the desktop consumes this report once for both layouts. file identity, review targets and the number of changed records use their existing fields. coverage has no bearing on the ability to inspect a file. a one-sided or negative pair, a contradictory state, or a future reason the client cannot interpret must never become a measured zero. keep the file identities and any independently usable rows. [checkout types](../../internal/checkout/checkout.go) · [desktop decoder](../../internal/fleetclient/response.go)

the renderer requires the new coverage contract. if coverage is missing or unknown, show `unavailable` and keep review targets. never infer coverage from aggregate numbers. when explicit coverage is recognized but a pair is malformed or contradicts retained rows, discard the invalid measurement and keep independently valid rows. a complete report must account for at least the sum of the retained pairs, and exactly their sum when every record reached the reader. stale hosts need the new gateway before their figures appear. an unavailable checkout request follows the view’s read-error path and supplies no file list.

## desktop layout and interaction

- use one heading and file-row formatter. the native sidebar has 32 cells including gutters. the wide managed shelf has 30 content cells. lay out both numeric columns against the actual right edge and align every visible pair with the title. reserve space for both signs, keep exact digits while they fit, and shorten the filename by terminal cell width. distinguish equal basenames by their parent paths where possible. compact large counts with a unit only under real pressure, such as `+12.3k`. a signed number must never be cut mid-value.
- keep the heading label bold, names in ordinary ink, and the existing strike on a deletion. use the terminal's adaptive moss and ember for positive magnitudes, quiet ink for either signed zero, and words for the exceptions above. when the entire measurement is unavailable, a quiet dash suffices for an unmeasured row. `NO_COLOR` keeps the signs, words and geometry in both desktop entry points. [palette](../../internal/sessionui/ground.go)
- keep the wide checkout threshold at 162 columns. allow up to twelve native file rows and three managed file rows. in managed view reserve space for the heading before admitting files and keep the selected citation reachable. reduce file rows before the heading as height shrinks. when conflict rows fold away, use the resolve action if visible, otherwise add the conflict count beside the label, e.g. `U2`. if the full heading overflows, shorten `uncommitted 100` to `100 files`, then compact large numbers as needed. `100 files U100 unavailable` fits the managed shelf. narrower managed shelves continue to serve selections. [native layout](../../internal/sessionui/side_pane.go) · [managed layout](../../internal/sessionui/passages_paint.go)
- clicking the heading opens the whole uncommitted patch. clicking anywhere on a file row, including either number, opens that exact file. use the existing checkout and file review requests with the displayed pane and worktree. keep review refusal feedback on hosts that cannot serve the requested review. paint-only changes to counts preserve a native click already in progress. limit managed click targets to their drawn shelf cells. [review requests](../../internal/sessionui/checkout_diff.go) · [managed checkout reads](../../internal/sessionui/passages_rail.go)
- refresh a visible checkout on entry, on becoming wide, after work finishes and when the report reaches one minute. reuse the views' existing refresh machinery and coalesce overlapping reads. keep the current frame during a same-target read. a failed refresh clears its stale numbers and file targets and reports checkout unavailability. switching panes, hosts or worktrees retires the old report immediately. leaving a managed view during a read must release or retire that read so reopening can fetch again. late replies cannot overwrite the new target. apply this to the browser and to managed `skid enter`. direct native `skid enter` opens the terminal alone. [native refresh](../../internal/sessionui/side.go) · [managed reply routing](../../internal/sessionui/session.go)

## implementation and proof

1. **host and wire.** implement classification and whole-checkout aggregation in `internal/checkout`, starting with the existing status stream, numstat parser and empty-tree helper. extend the response and require the explicit contract in the desktop.
2. **desktop.** share formatting, file identity and section review operands between the two layouts. integrate managed checkout read ownership, refresh and hit testing at the existing entry points. update the checkout and design references with the implemented behavior. [architecture](../architecture.md#checkouts) · [design language](../design-language.md)
3. **qualify on macbook.** run `scripts/check verify host` and exercise the following cases with a disposable checkout and a private terminal. for a detached rehearsal use dev-server's `scripts/rehearse-worktree`. keep named reports and frames outside scratch, reopen and hash them, and record fixture teardown separately from the verdict.

| case | pass condition |
| --- | --- |
| mixed text, binary and no newline | the example above gives `+42 −9`. apply `-diff` to an untracked text fixture and the host and opened diff both classify it as binary. changing only a submodule pointer contributes no text lines. |
| index and base | a staged edit reversed on disk is `+0 −0`. first-commit additions use the empty tree. a pure text rename is zero, a binary rename reads `binary`, and a rewritten rename counts once. deleting a two-line tracked file from the index and recreating its path gives a deletion of two and an addition of two. |
| clipped list and budget | move the same oversized untracked file across the 32-record boundary. the title says `partial` on both sides. repeat with the path-byte cap. replace it with a known binary and the title becomes exact in both positions. force a deadline after a successful comparison and its measured row survives. |
| wire cutover | a report without coverage keeps review targets and shows `unavailable`. check a new report with measured zero. a claimed `complete +5 −2` with one measured sibling and one `unmeasured` row displays `partial` and retains the sibling. |
| actual desktop views | open the same checkout in the native browser sidebar, embedded managed shelf and standalone managed entry. compare the title, common rows and review targets. inspect normal and short heights, 161/162-column transitions, large counts, duplicate basenames, folded conflicts and monochrome. open a file by clicking its deletion count. |
| refresh and return | edit while two sessions share a worktree. refresh both. switch away during a delayed read, fail a refresh, then reopen. numbers recover on the correct target, with the draft, citation selection and conversation position preserved. |

4. **release and verify the fleet.** merge after review and hosted checks. use the declared signing host and existing release procedure. publish the release, update its pin and run `scripts/check published-release TAG SHA`. update participating computers with `skid update --version TAG` through the usual installer. reopen running desktop browsers so they load the new renderer. [release procedure](../architecture.md#release) · [host update](../install.md#update)
5. **close on observed behavior.** for each updated checkout host, verify its running gateway version. from the reopened desktop, compare a dirty checkout's displayed heading and a file row with git on that host, including a remote host. verify a native and managed view of the same checkout. record any offline host as pending. close the issue after the candidate proof and live checks pass. record release, installation and live observations separately.
