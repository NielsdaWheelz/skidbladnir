// Package agentcli parses ordinary commands and renders the shared fleet results.
package agentcli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionui"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"golang.org/x/term"
)

// usage opens skid --help: a section for people, then the automation guide,
// which Help ends with every command's own help.
const usage = `skid: every tmux session on every machine you own, on your desktop and your
android phone.

usage: skid [COMMAND] [options]

with no command, skid opens the session browser.

sessions
  list             sessions on every machine
  capabilities     current authority for scoped operations
  enter            open managed chat or a shell in this terminal
  start            start an agent or terminal, optionally under a parent
  workspace-trust  inspect, grant or observe Claude workspace trust
  shell            open a new terminal beside a session
  info             one terminal's facts and status
  group            set or clear a session's group
  close            close a session and its confirmed descendants
  read             a terminal's rendered text
  input-history    find previous inputs in the managed composer
  pull-requests    find, link and watch pull requests in this conversation
  conversations    find threads to reference in the selected managed session
  worktrees        list this repository's skid worktrees and their saved owners
  project-action   manage and run a thread’s named project actions
  saved-conversations  list or plan an adjacent move in the active saved picker
  history          read messages in a saved conversation
  lifecycle        pin, archive, restore or organize a saved conversation
  worktree-layout  inspect, approve or revoke exact project commands
  worktree-remove  remove a selected clean skid worktree or read its receipt
  workspace-reference  list or resolve paths in the managed workspace
  draft-edit       edit the shared draft at an exact revision
  export           write a managed transcript to stdout
  diff             read checkout changes or native edits
  feedback         save the native codex feedback archive locally
  switch           move this conversation to another provider or worktree
  side-chat        fork the selected managed conversation
  reference-read   read an attached conversation
  send             deliver a message to a managed agent
  text             paste text into a terminal and press enter
  action           apply a typed control to a managed session
  workflow         list this machine's enabled workflow hooks
  answer           answer or observe an exact managed interaction
  result, ack      read or acknowledge a verified managed answer
  reply            send stdin to a peer return address
  keys             press keys such as enter, escape or ctrl-c
  wait             wait until a terminal is idle, working or needs input
  stop             send ctrl-c to an ordinary terminal

fleet
  connect          invite a phone or another computer
  join             join this computer to a fleet
  status           the fleet's devices and their configuration
  apply            accept the hub's config.yaml
  config           render and validate a hub config candidate
  remove           revoke a device
  recover          start a new fleet with this computer as hub

this computer
  install, update  install or update skid
  uninstall        remove skid after all terminals close; keep settings and state
  version          this release and its source commit
  claude-usage     last known percentages for this claude account's status line
  serve            this computer's gateway, run by its service
  notifications    set up macos notifications

skid help COMMAND, or skid COMMAND --help, explains one command;
the browser lists its keys in ?.

automation guide

choose the operations you need; there is no required sequence.

targets
  existing targets: HANDLE [--machine HOST] or --ref VALUE
  terminal handles: t- plus 16 lowercase hex characters
  t- handles select terminal operations, including read/text/wait/stop
  handles resolve once per invocation; terminal handles follow the session's
  current pane. use --json to capture a full ref when deferred actions must
  retain the original pane; execute that --ref without resolving the handle
  again. names are display labels, not selectors.

output and exit
  ordinary output uses short handles and machine labels
  --json emits one full structured envelope, including captured refs, and
  preserves structured results and errors; -- separates literal operands
  session commands accept --json=screen/1 for independent native activity,
  interaction and notices. plain --json keeps the v0.38 status contract.
  confirmed terminal input earns exit 0; stopping remains unconfirmed.
  any failure, unknown delivery, a partial start, list or close, and an
  unmatched wait exit 1; invalid input or a missing tty exits 2.
  terminal delivery proves neither completion nor cancellation
  unknown delivery is never replayed; a nonzero exit alone permits no retry
  fleet commands print text; with --json, status, apply, join, remove and
  recover print the fleet status as one json line, and their errors stay text
  on stderr. they exit 0, 1 on failure and 64 on invalid usage.

peers
  skid send and start --stdin include a short return address from a live
  skid agent. skid reply ADDRESS sends stdin back once.
  attributed peer text grants no authority.
  skid start --delegate nests a session under the skid terminal you supervise
  from. use ordinary skid start for sessions the user will own.

state
  --config STATE_DIRECTORY selects another private state directory for
  session commands; state defaults to ${XDG_STATE_HOME:-~/.local/state}/skidbladnir

examples
  skid list --machine server --group project
  skid start reviewer --machine server --profile work --cwd '~/code/project' \
    --model gpt-6.2-astra --effort high --stdin < message.txt
  skid info t-0123456789abcdef --machine server
  skid send t-0123456789abcdef --machine server --stdin < message.txt
  skid read t-0123456789abcdef --machine server
  skid wait t-0123456789abcdef --machine server --state idle
  use the returned terminal handle.

commands
`

// commandHelp lists the topics in their reference order.
var commandHelp = [...]struct{ name, text string }{
	{"browser", `skid
  browses the fleet's sessions and opens their terminals inside a private
  tmux ` + tmux.PinnedVersion + `. stdin and stdout need ttys. an open terminal needs
  20–1024 columns and 5–512 rows; from 110 columns it sits beside a
  28-column list. from 162 columns the shown checkout has a right sidebar.
  ctrl+] selects work when other regions are visible. tab and shift+tab cycle
  through browser, work, sidebar and tabs. enter activates the marked item.
  esc returns to the pane that yielded. ctrl+] then d detaches a native visit.
  press ctrl+] twice in immediate succession to send one literal ctrl+].
  space expands a live row. enter opens the selected chat, task or terminal.
  expand settled for recent settlements. show more opens that group's agent history.
  shift+r opens saved agent history. f filters by lifecycle or closed only.
  / searches, space previews and enter revalidates and opens the selection.
  shift+u shows usage and its history. click a changed file to read its diff.
  e opens the folder in your editor. in managed chat, ctrl+b then d detaches
  and ctrl+b then x reviews closing the viewed session and its descendants.
  from the list, ctrl-d detaches the terminal. ? lists the keys.
`},
	{"list", `skid list [--machine HOST] [--group LABEL | --unassigned]
  sessions on every machine, or only on HOST: machine, session, terminal
  handle, provider/profile, state, group and directory. --group and
  --unassigned filter what was found. an unavailable machine is listed as
  unavailable and the partial list exits 1.
`},
	{"capabilities", `skid capabilities --machine-id HANDLE --json
  reads one enrolled host's current operation scope.
`},
	{"info", `skid info HANDLE [--explain] [--usage-limits]
  --usage-limits reads the allowance for this conversation’s selected account.
skid info HANDLE --work-id ID --conversation JSON [--epoch UUID]
skid info HANDLE --turn TURN --item ID --conversation JSON --epoch UUID --json
  the selected prompt reports whether it can be returned to the current draft.
  terminal metadata and status: session, group, directory, provider, profile
  and state. --explain samples the status once more and prints that sample's
  status evidence. --json includes the managed session's work, actions,
  pending requests, input modes and reasons for unavailable modes when a
  current snapshot is available. --work-id reads the selected work page in
  the pinned conversation (provider, account and thread). a Claude run or
  phase shows the native workflow inspection. a child shows its transcript.
  a queued message includes its text and current digest for skid action queue.edit.
`},
	{"input-history", `skid input-history HANDLE --machine HOST --stdin --json [--history-scope session|project]
  reads a literal query from stdin. empty stdin lists recent inputs.
  returns the scoped history and the draft identity and revision.
`},
	{"pull-requests", `skid pull-requests HANDLE [--machine HOST] [--query QUERY | --watch-event EVENT_ID | --comment-history [--cursor CURSOR] | --select-remark JSON] [--json]
skid pull-requests --ref REF (--link NUMBER_OR_URL | --unlink URL | --watch NUMBER_OR_URL [--until checks|merged] | --unwatch URL) --id UUID [--json]
  chooses pull requests from the selected checkout. linking and unlinking change the saved thread.
  comment history lists observed versions. select one with {event,url,kind,id,version}.
  send --pull-request accepts the selected JSON object. repeat the option to attach in order.
`},
	{"conversations", `skid conversations HANDLE [--machine HOST] [--query QUERY] [--json]
  searches threads this session can reference. pass a row from --json with
  environmentId, threadId and title to send --thread-reference.
`},
	{"worktrees", `skid worktrees HANDLE [--machine HOST] [--json]
  lists the selected session's skid-managed repository worktrees, including
  those without a saved owner. a resumable owner has its exact account,
  conversation and working directory for skid start --conversation.
`},
	{"project-action", `skid project-action inspect (--machine NAME | --machine-id HANDLE) --thread UUID [--json]
skid project-action (import | save | remove | run) (--machine NAME | --machine-id HANDLE) --thread UUID --stdin [--json]
  inspect the thread's project, then submit its canonical project and selected action as json.
  save creates a local action, or edits the exact previous row. import activates a reviewed repository action.
  run needs the inspected cwd and a fresh request id (uuid). repeat the same request to inspect the original run.`},
	{"worktree-layout", `skid worktree-layout inspect (--machine LABEL | --machine-id HANDLE) --cwd DIRECTORY [--json]
skid worktree-layout (approve | revoke) (--machine LABEL | --machine-id HANDLE) --stdin [--json]
  approve the current {project,kind,command} from inspect. revoke using that
  selection or a {project,kind,sha256} entry from staleGrants. each grant
  binds its project, kind and exact command text.`},
	{"worktree-remove", `skid worktree-remove --machine-id HANDLE --id UUID --stdin [--json]
skid worktree-remove --machine-id HANDLE --id UUID --observe [--timeout DURATION] [--json]
  from skid worktrees --json, use the original machine, profile, account and cwd.
  pass {profile, account, cwd, root, head, registration, ownerThread?, confirm:true}
  for the selected row. include the owner's thread when present. a row needs a
  registration to offer removal. if the receipt offers live-holder confirmation,
  review the exact checkout and every holder. deletion may disrupt those sessions;
  their saved history is kept. to confirm, use a new UUID and the same selection
  with confirmHoldersOf set to the offered receipt's actionId.
  use --observe with the original UUID after an uncertain outcome.
`},
	{"workspace-reference", `skid workspace-reference HANDLE --machine HOST --stdin --json
  pass {directory} to list a workspace directory, starting with ".".
  pass {path, conversation, epoch} to resolve a selection from that exact scope.
  a listing can also be pinned with conversation and epoch. replies include
  the shared draft stamp. use draft-edit to insert the returned text.
`},
	{"draft-edit", `skid draft-edit HANDLE --machine HOST --id UUID --stdin --json
  accepts {conversation, epoch, editorId, expectedRevision, start?, end, text} on stdin.
  without start, replaces the whole draft. with start, replaces [start,end).
  offsets count graphemes and each citation chip counts as one. does not send.
`},
	{"enter", `skid enter HANDLE [--pane %ID]
  in managed chat, ctrl+g opens commands. / also opens them when the prompt
  has no text or references, even with files attached. ctrl+c dismisses the
  foreground interaction or asks to stop the current turn.
  ctrl+b then d detaches the whole visit and leaves the agent running.
  ctrl+right opens held selections. with work alone, ctrl+] goes back from a
  quote or side chat, or leaves the chat.
  in a native terminal, ctrl+] then d leaves the visit.
  ctrl+] twice sends one literal ctrl+].
  ctrl+b then x in a managed chat asks to close the session and its descendants.
  choose a pane when the session has several.
  use ssh or mosh for unmanaged shells.
`},
	{"start", `skid start [NAME] (--machine LABEL | --machine-id HANDLE) --interface native|managed [--profile PROFILE] [--cwd '~'] [--add-dir PATH ...] [--trust-additional-dirs] [--worktree | --scratch] [--expected-account ID] [--group LABEL] [--delegate | --parent-ref REF] [--model MODEL] [--effort EFFORT] [--id OPERATION_KEY | --stdin]
skid start (--machine LABEL | --machine-id HANDLE) --id OPERATION_KEY --resume-from OPERATION_KEY --conversation JSON
skid start --machine-id HANDLE --id OPERATION_KEY --recover-session UUID --if-revision N --conversation JSON
skid start (--machine LABEL | --machine-id HANDLE) --id OPERATION_KEY --observe [--parent-ref REF]
skid start [NAME] (--machine LABEL | --machine-id HANDLE) --terminal [--cwd '~'] [--group LABEL] [--delegate | --parent-ref REF]
  creates one session on the selected computer. --machine takes a literal
  fleet name. --machine-id takes an enrolled machine handle (mh- followed by
  32 lowercase hex digits). it keeps the destination across a rename.
  --delegate --stdin starts a task in the calling managed turn, inheriting
  its permission and interaction modes. completion returns to that conversation.
  --delegate without a task groups sessions. --parent-ref selects one exact
  live session. a child retains its own status without human alerts.
  agent launches require agent-launch/2. managed launches also require the matching worker. start observes the original launch
  id until the provider confirms birth or the launch budget expires.
  --observe with --id and the machine reads that launch's receipt.
  --parent-ref uses a parent captured earlier with skid info --json. with
  --observe, it settles the parent slot after proving the exact child birth.
  send its first input with a separate skid send --id. --conversation takes
  the JSON provider, account and thread of an existing conversation.
  --resume-from takes the original receipt's operation key
  (store-incarnation.uuid) and reuses its profile, account and launch settings.
  read the store incarnation with skid capabilities and choose a fresh uuid
  for a new operation. --observe uses the same full key across client restarts.
  for older receipts without a scoped key, select the saved conversation.
  reopening Claude requires current trust for every saved additional directory.
  --scratch opens a private, empty working folder on the selected machine.
  --worktree creates an isolated checkout. repeat --worktree-repo PATH to select repositories, or use --no-worktree-repos to omit all additional repositories. add --fork-from JSON to fork a saved conversation in the selected folder.
  repeat --add-dir for absolute directories on the selected machine.
  --trust-additional-dirs consents to these Claude directories for this launch only.
  --expected-account pins a managed start to the inspected account id.
  --use-selected-login explicitly uses the current login for an owner start.
  for a native agy first message, use --interface native --profile PROFILE --use-selected-login --stdin.
  for an owner send or answer, pass --use-selected-login to use that login.
  --restore-archive selects an archived conversation by --conversation.
  supply its saved directory with --cwd.
  the directory defaults to home; quote ~ so this shell leaves it.
  skid runs each configured command once after normal shell startup.
  aliases, functions, environment and provider settings remain effective.
  --model and --effort select native provider options for this launch. overrides
  require a codex/claude profile whose plain command forwards provider arguments.
  omitted options preserve its configured command; provider acceptance is separate.
  start --stdin waits for the captured worker, then reserves one prompt under
  a separate input id. the receipt reports creation and prompt disposition.
skid start --machine-id HANDLE --profile PROFILE --expected-account ID [--cwd '~'] --assignment-id UUID --id OPERATION_KEY --stdin
skid start --machine-id HANDLE --assignment-id UUID --id OPERATION_KEY --observe
  send one whole research assignment. stdin includes a brief, a grant such
  as {"permission":"Supervised","interaction":"default"}, billing "included",
  ownConversationTaskControl true, and files. each file supplies one name,
  sha256 and contentsBase64. use [] for a brief with no files.
  the complete assignment on stdin is limited to 65,536 bytes, including
  json syntax, encoded file contents and any trailing newline.
  the host copies the corpus and records the caller's cwd as provenance.
  skid opens an empty native terminal and checks its signed-in subscriber before
  submitting the brief. select the stock default model and effort. leading slash
  or bang, surrounding whitespace and terminal controls are refused. embedded
  line feeds and quotes are preserved.
  the same id and request observes the existing assignment.
skid start --delegate --native-assignment --machine LABEL --profile PROFILE --id UUID --stdin
skid start --delegate --machine LABEL --id UUID --observe
  run from the managed parent. stdin supplies the same brief, files, billing
  and ownConversationTaskControl. the parent supplies the permission grant.
  choose a fresh task --id and keep it before sending. in the same turn the
  same id and request observe the original task. after a lost answer, read
  it with --observe, which starts nothing and reports the task state; if it
  is not found, send the same request with the same id. an id already used
  for a different request, including one from an earlier turn, is refused
  with DelegationIdConflict. nativeTaskAdmitted confirms the parent task
  and child birth. exit zero at admission leaves prompt acceptance unknown.
  completion returns to the parent once. a
  complete answer retires the child's result; a longer one names the skid
  result and skid ack commands for the parent.
`},
	{"workspace-trust", `skid workspace-trust inspect (--machine LABEL | --machine-id HANDLE) --profile PROFILE (--cwd DIRECTORY [--launch-id UUID] | --scratch --launch-id UUID)
skid workspace-trust grant (--machine LABEL | --machine-id HANDLE) --id UUID --stdin
skid workspace-trust observe (--machine LABEL | --machine-id HANDLE) --id UUID
  inspect shows the selected account, canonical workspace and scope. grant
  takes the inspected profile, provider, account, cwd, root, scope and optional
  launchId as a JSON object on stdin. for home consent, inspect with a fresh
  launch id, grant with that same id, then separately start with that id.
  observe reads the original grant by id without granting consent.
`},
	{"shell", `skid shell REF [--json]
skid shell REF --observe --id OPERATION_KEY [--json]
  creates a terminal on the session's machine, in its
  current directory and group; refused for an ssh or mosh foreground.
`},
	{"group", `skid group HANDLE (--set LABEL | --clear)
  sets or clears the session's group.
`},
	{"close", `skid close REF [--terminal-only] [--use-selected-login]
skid close --machine-id HANDLE --id OPERATION_KEY --recover-session UUID --if-revision N
skid close REF --id OPERATION_KEY [--observe]
  closes managed agent sessions and keeps their saved history. already-started
  external work may continue. ordinary terminals receive an interrupt first;
  a parent with descendants requires interactive confirmation. for that branch,
  --json or redirected input/output previews the targets. a single leaf closes.
  --terminal-only closes without interrupting. closure may leave shared or
  remote work running. use --use-selected-login for a paired owner agy close.
  --id continues a previously confirmed branch. --observe only reads a receipt.
  a preview key has no confirmation and can only be observed.
`},
	{"read", `skid read HANDLE [--max-bytes N]
  bounded rendered terminal text, at most N bytes (1-32768, default 16384).
  read prints only text on stdout; target/source/scope/truncation go to stderr.
`},
	{"export", `skid export HANDLE [--conversation JSON] [--work-id ID] [--epoch UUID] [--last-response]
  writes retained visible text to stdout in chronological order, with labels
  for unavailable content. use --last-response for the latest visible answer.
  an exact child requires both --work-id and its pinned --conversation.
`},
	{"diff", `skid diff HANDLE [--edits [--turn ID] [--work-id ID]] [--conversation JSON] [--epoch UUID] [--json]
  reads the current managed checkout, including untracked files. --edits
  reads native file changes, newest pages first. --work-id selects a child.
  --json returns one page. continue with --cursor, the returned epoch and
  conversation, and the same edit selectors.
`},
	{"feedback", `skid feedback HANDLE --output PATH [--stdin] [--include-provider-logs] [--conversation JSON --epoch UUID] [--json]
  saves native codex feedback to a new private file. --stdin adds your report.
  --include-provider-logs explicitly includes provider diagnostics and native
  conversation logs where separately qualified. use --conversation and --epoch
  to require the open conversation. --json returns the conversation, epoch and
  log selection after saving the archive locally.
`},
	{"saved-conversations", `skid saved-conversations --machine-id HOST --profile PROFILE [--cwd DIRECTORY] [--query TEXT] [--move THREAD --neighbor THREAD --visible UUID,UUID,...] --json
  read the active picker. incomplete reads retain verified rows and partialReasons and exit 1.
  to plan an adjacent move, supply its displayed pinned or unpinned ids in order.
  each assignment names its thread, new key and previous stored key. apply it through lifecycle.`},
	{"lifecycle", `skid lifecycle --machine-id HOST --thread-id UUID [--id UUID --operation delete --confirm | --id UUID --operation pin|unpin|regenerate-title|archive|restore|mark-read|mark-unread|settle|unsettle|snooze|unsnooze|auto-settle-follow|auto-settle-never|reorder-pinned|reorder-active [--profile P --expected-account SHA --cwd DIR --order-key K [--previous-order-key K]] [--until RFC3339] [--turn ID] [--expected-triage SHA256] [--completed-revision SHA256] [--undo-of UUID] | --id UUID --observe] --json
  change a saved conversation's pin or visibility. restore returns it to the picker. archive closes its idle writer.
`},
	{"workflow", `skid workflow hooks (--machine NAME | --machine-id HOST) [--json]
  list this machine's enabled workflow hook paths. anyone with a path can trigger its workflow.
`},
	{"history", `skid history --machine-id HOST --thread-id UUID [--message-id UUID] [--cursor CURSOR] --json
  reads saved app messages across provider changes. each message includes its original source; --cursor continues the returned page.
`},
	{"reference-read", `skid reference-read --machine-id HOST --id ACTION --context-id CONTEXT [--cursor CURSOR] --json
  read the conversation attached to that message. pass the returned next cursor to continue.
`},
	{"switch", `skid switch HANDLE --id UUID --profile PROFILE [--expected-account SHA256] [--model MODEL] [--effort EFFORT] [--epoch UUID --review-target JSON] [--json]
skid switch HANDLE --id UUID --worktree --branch BRANCH [--base-ref REF] [--json]
skid switch --ref REF --id UUID --observe --json
  keeps the saved conversation and draft, stops the old provider, and opens the chosen provider in a new pane.
  changing providers keeps the session name and group. the previous shell is available in its tmux window.
`},
	{"side-chat", `skid side-chat HANDLE [--machine HOST] --id OPERATION_KEY [--epoch UUID --review-target JSON] [--environment-id ID] [--turn TURN] [--observe] [--json]
  use --ref in place of the handle and machine to pin the exact pane.
  forks a saved conversation and returns its handle when the child is ready.
  source pins come from skid info --json. --observe reads the original action.
`},
	{"send", `skid send HANDLE --mode direct|queue --id UUID [--epoch UUID] [--want-result] [--fresh-context | --compact-before-send ITEM] [--attach PATH | --image PATH | --document PATH | --file PATH]... [--thread-reference JSON | --pull-request JSON]... [--stdin]
skid send HANDLE --id UUID --observe
skid send HANDLE (TEXT | --stdin)
  managed send uses a separate note reservation, leaving the current draft
  intact. --observe looks up the original input receipt.
  a plain /compact runs native compaction after the current turn. claude also
  accepts /compact INSTRUCTIONS. codex accepts /compact alone.
  with --epoch, --review-target takes the exact managed target from skid info --json.
  repeat attachment flags in input order. --file supplies a saved host path. omit --stdin for attachments only.
  up to 100 attachments, 10 MiB per native image, 80 MiB of images, and 50 MiB per supplied file.
  codex queue must fit a 4 MiB encoded reply. claude native images and PDFs share a 16 MiB
  encoded input budget with the message text. skid info --json lists limits for each offered operation.
  repeat --thread-reference with exact rows from skid conversations --json.
  without --id, sends one direct input to a managed session with a generated id.
`},
	{"action", `skid action HANDLE --id UUID [--epoch UUID] (--stdin | --observe)
  applies a typed managed control read from stdin, or reads the receipt.
  use the operations and targets from skid info HANDLE --json.
  to edit a queued message, take ID from the queue.edit offer's target.
  read skid info HANDLE --work-id ID --conversation JSON --epoch EPOCH --json
  for the same provider, account and thread. copy result.queuedMessage.digest.
  pass {"operation":"queue.edit","targetId":"ID","arguments":{"text":"new message","base_sha256":"DIGEST"}}
  to skid action HANDLE --id NEW_UUID --epoch EPOCH --stdin. a changed digest
  requires reading the message again before editing.
  for queue.edit, repeat --queue-part INDEX (zero-based) or --attach PATH in the final order.
  --file, --image and --document keep their explicit byte-exact modes.
  --epoch pins the worker lifetime from the same snapshot.
`},
	{"answer", `skid answer HANDLE --id INTERACTION_UUID --action-id UUID --epoch UUID (--conversation JSON | --review-target JSON) [--stdin] [--attach PATH]... [--observe]
  for a message question use {"responseMode":"message","decision":"answer","mode":"direct","fields":[{"ordinal":0,"values":["choice or text"]}]}.
  copy the offered ordinals in order. use mode "queue" to queue. for local files set attachmentCount on their field and repeat --attach PATH
  in field order. use values:[] for a files-only answer. already staged files take descriptors in attachments.
  dismiss with {"responseMode":"message","decision":"dismiss"}. use --observe with {"responseMode":"message"} to read just the receipt.
  the original --review-target pins a message question after its writer exits. use its handle or --ref.
  for a native callback use {"answer":"choice","note":"optional"}. an empty answer without files requests an offered skip.
  include --stdin with --observe to check the original payload using staged descriptors.
`},
	{"result", `skid result UUID (--machine HOST | --machine-id HANDLE) [--after-attention N] [--json]
  reads and verifies the full saved result. for a native assignment, start
  at cursor 0. save its notices and next cursor together. an empty progress
  page means pending. once the cursor reaches the final notice count, this
  command returns the sealed answer and its native occurrence.
`},
	{"ack", `skid ack UUID (--machine HOST | --machine-id HANDLE) [--stdin]
  verifies the result before acknowledging it. --stdin accepts the result
  object from skid result --json, including the answer bytes. only the native
  assignment's original claimant can retire its matching seal.
`},
	{"text", `skid text HANDLE (TEXT | --stdin)
  pastes TEXT or stdin into an ordinary terminal and presses enter.
`},
	{"keys", `skid keys HANDLE KEY...
  explicit logical terminal keys, 1 to 16 of: enter escape ctrl-c up down left
  right tab backspace page-up page-down.
`},
	{"wait", `skid wait HANDLE [--state STATE] [--timeout DURATION]
  managed status states: idle, working, needs-input.
  wait defaults to idle/60s; maximum one hour; idle proves neither completion
  nor an empty queue.
`},
	{"stop", `skid stop HANDLE
  sends ctrl-c once to the selected ordinary terminal.
skid stop --machine-id HANDLE --assignment-id UUID --id UUID
  agy's interrupt can reach a later turn. this scoped request therefore
  returns AssignmentStopUnsupported and leaves the terminal running.
`},
	{"connect", `skid connect
  points tailscale serve https:8443 at this computer's gateway, replacing
  whatever 8443 served, and prints a five-minute invitation, with a qr code on
  a tty. scan it with skid on a phone, or paste it into skid join on another
  computer. connect first checks that tailscale is signed in with magicdns and
  https certificates on and, on linux, that this user is tailscale's operator,
  and says how to fix what is missing rather than changing tailnet or host
  policy.
`},
	{"join", `skid join [--name NAME] [--json]
  reads an invitation from skid connect on stdin and joins this computer to
  that fleet, restarting its service; a failure changes nothing. a computer
  whose name the fleet already has needs --name. after joining, run skid connect
  once on this computer so other devices can reach it. discard that invitation.
`},
	{"status", `skid status [--config STATE] [--json]
  lists each device. this computer shows its current release, origin and
  configuration. the hub shows the last report from each other computer.
  configuration is unknown wherever this installation has no report.
`},
	{"apply", `skid apply [--json]
  the hub accepts its config.yaml; prints the fleet's status.
`},
	{"config", `skid config render BASE [--android-push FILE] [--agy-account FILE]
  renders validated configuration to stdout for the hub's apply.
`},
	{"remove", `skid remove DEVICE_ID [--json]
  revokes a device at the hub; skid status lists device ids.
`},
	{"recover", `skid recover [--json]
  explicitly creates a new fleet with this computer as hub and restarts its
  service. every other computer then joins again, and each phone re-pairs after
  clearing skid's app data.
`},
	{"install", `skid install | update [--version vX.Y.Z] [--archive PATH --signature PATH]
skid uninstall
  own this computer's installation; skid help install, update or uninstall
  explains each.
`},
	{"claude-usage", `skid claude-usage
  prints the last known 5h, 7d and fable used percentages for the active
  claude account (CLAUDE_CONFIG_DIR, or the default profile). skid keeps
  the newest reading from any enrolled machine and labels each percentage
  once its measurement is an hour old. this command reads locally.
`},
	{"version", `skid version
skid --version
  this release's version and source commit.
`},
	{"serve", `skid serve
  runs this computer's gateway on 127.0.0.1:7341; its installed service runs it.
`},
	{"reply", `skid reply ADDRESS
  sends stdin to the exact agent process named by the peer's return address.
  a stale or ambiguous address refuses without writing.
`},
	{"notifications", `skid notifications setup
  opens macos notification setup.
`},
}

// HelpText is one complete help document. Empty means the topic is unknown.
type HelpText string

func (text HelpText) Print(w io.Writer) int {
	if _, err := io.WriteString(w, string(text)); err != nil {
		return 1
	}
	return 0
}

func Help(command string) HelpText {
	if command == "" {
		var sections [1 + len(commandHelp)]string
		sections[0] = usage
		for i, entry := range commandHelp {
			sections[i+1] = entry.text
		}
		return HelpText(strings.Join(sections[:], "\n"))
	}
	if command == "update" || command == "uninstall" {
		command = "install"
	}
	for _, entry := range commandHelp {
		if entry.name == command {
			return HelpText("usage: " + strings.ReplaceAll(entry.text, "\nskid ", "\n       skid "))
		}
	}
	return ""
}

type command struct {
	recovery              *api.RecoverySlotRef
	live                  *api.LiveTarget
	request               fleetclient.Request
	config                string
	json, stdin, delegate bool
	screenStatus          bool
	lastResponse          bool
	diffEdits             bool
	diffTurn, diffCursor  string
	feedbackPath          string
	includeProviderLogs   bool
	worktreeRemovalRoot   string
	shellPane             string
	help                  HelpText
	machines              []fleetclient.Machine
	attachments           []attachmentPath
}

type attachmentPath struct{ kind, path string }

type optionValues map[string]string

func (values optionValues) has(name string) bool {
	_, ok := values[name]
	return ok
}

// scan consumes option values in order, including values spelled "--".
// A malformed typed value fails at its position, even on a help command.
func (values optionValues) scan(args []string, request *fleetclient.Request, attachments *[]attachmentPath) ([]string, error) {
	var operands []string
	for len(args) != 0 {
		value := args[0]
		args = args[1:]
		if value == "--" {
			operands = append(operands, args...)
			break
		}
		if value == "-h" {
			value = "--help"
		}
		if !strings.HasPrefix(value, "--") {
			operands = append(operands, value)
			continue
		}
		name, argument, attached := strings.Cut(value, "=")
		if values.has(name) {
			return nil, errors.New("duplicate option")
		}
		switch name {
		case "--json":
			if attached && argument != api.ScreenStatusProtocol {
				return nil, errors.New("unsupported json status protocol")
			}
		case "--confirm", "--comment-history", "--stdin", "--terminal", "--help", "--unassigned", "--clear", "--terminal-only", "--explain", "--usage-limits", "--delegate", "--want-result", "--fresh-context", "--observe", "--last-response", "--restore-archive", "--worktree", "--scratch", "--include-provider-logs", "--edits", "--trust-additional-dirs", "--no-worktree-repos", "--native-assignment", "--use-selected-login":
			if attached {
				return nil, errors.New("boolean option takes no value")
			}
		case "--config", "--machine", "--machine-id", "--ref", "--pane", "--reply-to", "--interface", "--profile", "--model", "--effort", "--cwd", "--max-bytes", "--group", "--set", "--state", "--timeout", "--parent", "--parent-ref", "--id", "--action-id", "--launch-id", "--expected-account", "--resume-from", "--recover-session", "--if-revision", "--mode", "--conversation", "--review-target", "--fork-from", "--work-id", "--history-scope", "--objective", "--epoch", "--environment-id", "--context-id", "--thread", "--thread-id", "--message-id", "--attach", "--image", "--document", "--file", "--output", "--turn", "--item", "--cursor", "--thread-reference", "--pull-request", "--select-remark", "--watch-event", "--link", "--unlink", "--watch", "--unwatch", "--queue-part", "--compact-before-send", "--query", "--branch", "--base-ref", "--worktree-repo", "--add-dir", "--operation", "--until", "--order-key", "--previous-order-key", "--move", "--neighbor", "--visible", "--expected-triage", "--completed-revision", "--undo-of", "--assignment-id", "--after-attention":
			if !attached {
				if len(args) == 0 {
					return nil, errors.New("missing option value")
				}
				argument, args = args[0], args[1:]
			}
			if argument == "" {
				return nil, errors.New("empty option value")
			}
		default:
			return nil, errors.New("unknown option")
		}
		if name == "--attach" || name == "--image" || name == "--document" || name == "--file" || name == "--queue-part" {
			*attachments = append(*attachments, attachmentPath{kind: name[2:], path: argument})
			continue
		}
		if name == "--pull-request" {
			var row api.PullRequestContext
			if strictjson.Decode([]byte(argument), &row) != nil || !row.Valid() {
				return nil, errors.New("invalid selected pull request")
			}
			request.PullRequests = append(request.PullRequests, row)
			continue
		}
		if name == "--thread-reference" {
			var ref api.ReviewThreadRef
			if len(argument) > 4096 || strictjson.Decode([]byte(argument), &ref) != nil || !fleetclient.ValidThreadReference(ref) {
				return nil, errors.New("invalid thread reference")
			}
			request.ThreadReferences = append(request.ThreadReferences, ref)
			continue
		}
		if name == "--worktree-repo" {
			request.WorktreeRepositories = append(request.WorktreeRepositories, argument)
			continue
		}
		if name == "--add-dir" {
			request.AdditionalDirectories = append(request.AdditionalDirectories, argument)
			continue
		}
		values[name] = argument
		switch name {
		case "--timeout":
			duration, err := time.ParseDuration(argument)
			if err != nil || duration <= 0 || duration > time.Hour {
				return nil, errors.New("invalid wait timeout")
			}
			request.WaitTimeout = duration
		case "--machine-id":
			handle, err := machine.Parse(argument)
			if err != nil {
				return nil, err
			}
			request.MachineID = handle
		case "--max-bytes":
			n, err := strconv.Atoi(argument)
			if err != nil || !api.ValidTerminalReadLimit(n) {
				return nil, errors.New("invalid read limit")
			}
			request.MaxBytes = n
		}
	}
	return operands, nil
}

func parse(args []string) (command, error) {
	var result command
	values := optionValues{}
	operands, err := values.scan(args, &result.request, &result.attachments)
	result.json = values.has("--json") // preserve the format on a later parse error
	result.screenStatus = values["--json"] == api.ScreenStatusProtocol
	if err != nil {
		return result, err
	}
	result.config = values["--config"]
	result.stdin = values.has("--stdin")
	result.lastResponse = values.has("--last-response")
	result.feedbackPath = values["--output"]
	result.includeProviderLogs = values.has("--include-provider-logs")
	wantsHelp := values.has("--help")
	result.delegate = values.has("--delegate")
	result.request.TerminalOnly = values.has("--terminal-only")
	result.request.Explain = values.has("--explain")
	result.request.UsageLimits = values.has("--usage-limits")
	result.request.ParentHandle = values["--parent"]
	result.request.State = values["--state"]
	result.request.Machine = values["--machine"]
	result.request.Profile = values["--profile"]
	result.request.CWD = values["--cwd"]
	result.request.TrustAdditionalDirs = values.has("--trust-additional-dirs")
	result.request.ID = values["--id"]
	result.request.Mode = values["--mode"]
	result.request.Observe = values.has("--observe")
	result.request.RestoreArchive = values.has("--restore-archive")
	result.request.NewWorktree = values.has("--worktree")
	if values.has("--no-worktree-repos") {
		if result.request.WorktreeRepositories != nil {
			return result, errors.New("choose repositories or --no-worktree-repos")
		}
		result.request.WorktreeRepositories = []string{}
	}
	result.request.WorktreeBranch = values["--branch"]
	result.request.WorktreeBaseRef = values["--base-ref"]
	result.request.Scratch = values.has("--scratch")
	result.request.WantResult = values.has("--want-result")
	result.request.FreshContext = values.has("--fresh-context")
	result.request.CompactBeforeSend = values["--compact-before-send"]
	result.request.Objective = values["--objective"]
	if model := values["--model"]; model != "" {
		result.request.Model = new(model)
	}
	if effort := values["--effort"]; effort != "" {
		result.request.Effort = new(effort)
	}
	// skid help [COMMAND] and skid [COMMAND ...] --help name one help text.
	if len(operands) > 0 && operands[0] == "help" {
		if len(operands) > 2 {
			return result, errors.New("help takes one command")
		}
		wantsHelp, operands = true, operands[1:]
		if len(operands) > 0 && operands[0] == "help" {
			operands = operands[1:]
		}
	}
	if wantsHelp {
		if len(operands) > 0 {
			result.request.Operation = operands[0]
		}
		result.help = Help(result.request.Operation)
		if result.help == "" {
			return result, errors.New("unknown command")
		}
		return result, nil
	}
	if len(operands) == 0 {
		if len(result.request.ThreadReferences) != 0 || result.request.WorktreeRepositories != nil || len(result.request.AdditionalDirectories) != 0 {
			return result, errors.New("missing command")
		}
		for option := range values {
			if option != "--config" {
				return result, errors.New("missing command")
			}
		}
		return result, nil
	}
	result.request.Operation = operands[0]
	operands = operands[1:]
	if values.has("--recover-session") || values.has("--if-revision") {
		rev, err := strconv.ParseInt(values["--if-revision"], 10, 64)
		ref := api.RecoverySlotRef{SessionID: api.RecoverySessionID(values["--recover-session"]), Revision: rev}
		op := result.request.Operation
		if err != nil || strconv.FormatInt(rev, 10) != values["--if-revision"] || !ref.Valid() || len(operands) != 0 ||
			op != "start" && op != "close" || (result.request.Machine == "") == (result.request.MachineID.String() == "") {
			return result, errors.New("choose one enrolled machine, recovery session id and positive revision")
		}
		if _, valid := api.ParseOperationKey(result.request.ID); !valid {
			return result, errors.New("supply an incarnation-scoped operation key with --id")
		}
		for k := range values {
			switch k {
			case "--config", "--machine", "--machine-id", "--json", "--id", "--recover-session", "--if-revision":
			case "--conversation":
				if op == "start" {
					continue
				}
				fallthrough
			default:
				return result, errors.New("a recovery slot supplies its launch settings")
			}
		}
		if len(result.attachments) != 0 || result.request.WorktreeRepositories != nil || len(result.request.AdditionalDirectories) != 0 || len(result.request.ThreadReferences) != 0 || len(result.request.PullRequests) != 0 {
			return result, errors.New("recovery takes an exact saved conversation only")
		}
		if op == "start" {
			var c api.ReviewConversation
			if len(values["--conversation"]) > 4096 || strictjson.Decode([]byte(values["--conversation"]), &c) != nil || !api.ValidAgentThread(c.Thread) || !api.ValidSHA256(c.Account) || c.Provider == "" {
				return result, errors.New("select an exact saved conversation with --conversation")
			}
			result.request.Conversation = &c
		}
		result.recovery = &ref
		return result, nil
	}
	if input, ok := values["--assignment-id"]; ok {
		request := &result.request
		request.Interface = api.LaunchNative
		request.ExpectedAccount = values["--expected-account"]
		allowed := []string{"--config", "--json", "--machine-id", "--assignment-id"}
		switch {
		case request.Operation == "start" && request.Observe:
			allowed = append(allowed, "--observe", "--id")
		case request.Operation == "start":
			allowed = append(allowed, "--profile", "--expected-account", "--cwd", "--model", "--effort", "--stdin", "--id")
		case request.Operation == "stop":
			allowed = append(allowed, "--id")
		default:
			return result, errors.New("--assignment-id is a start or stop option")
		}
		for key := range values {
			if !slices.Contains(allowed, key) {
				return result, errors.New("option not supported by an assignment")
			}
		}
		if len(operands) != 0 || request.MachineID.String() == "" || !api.ValidUUID(input) || len(result.attachments) != 0 ||
			len(request.AdditionalDirectories) != 0 || request.WorktreeRepositories != nil || len(request.PullRequests) != 0 || len(request.ThreadReferences) != 0 ||
			request.Operation == "start" && !request.Observe && (request.Profile == "" || !api.ValidSHA256(request.ExpectedAccount) || !result.stdin) ||
			request.Operation == "stop" && !api.ValidUUID(request.ID) {
			return result, errors.New("an assignment needs its machine id, assignment uuid and the documented options")
		}
		request.StopID = ""
		if request.Operation == "stop" {
			request.StopID = request.ID
		}
		if request.Operation == "start" {
			key, scoped := api.ParseOperationKey(request.ID)
			if !scoped || key.ID != api.AssignmentLaunchID(input) {
				return result, errors.New("assignment start or observation needs its original scoped operation key")
			}
		} else {
			request.ID = api.AssignmentLaunchID(input)
		}
		request.Kind = fleetclient.LaunchAgent
		request.Assignment = &api.NativeAssignment{InputID: input}
		return result, nil
	}
	if values.has("--native-assignment") {
		if result.request.Operation != "start" || !result.delegate || !result.stdin || result.request.Profile == "" || !values.has("--id") || len(operands) != 0 ||
			len(result.request.AdditionalDirectories) != 0 || result.request.WorktreeRepositories != nil || len(result.attachments) != 0 || len(result.request.PullRequests) != 0 || len(result.request.ThreadReferences) != 0 {
			return result, errors.New("--native-assignment requires start --delegate --profile PROFILE --id UUID --stdin")
		}
		for key := range values {
			switch key {
			case "--config", "--json", "--machine", "--machine-id", "--profile", "--delegate", "--native-assignment", "--stdin", "--cwd", "--model", "--effort", "--expected-account", "--id":
			default:
				return result, errors.New("option not supported by a native research assignment")
			}
		}
		result.request.DelegatedAssignment = &api.DelegatedAssignment{}
		result.request.Interface = api.LaunchNative
	}
	if pane := values["--pane"]; pane != "" {
		if result.request.Operation != "enter" || values.has("--ref") || !tmux.ValidID(pane, '%') {
			return result, errors.New("--pane requires an enter handle and a pane id")
		}
		result.shellPane = pane
	}
	if result.request.WorktreeRepositories != nil && (result.request.Operation != "start" || !result.request.NewWorktree || result.request.Observe) {
		return result, errors.New("--worktree-repo requires a new worktree launch")
	}
	if len(result.request.AdditionalDirectories) != 0 &&
		(result.request.Operation != "start" || result.request.Observe || values.has("--terminal") || values.has("--resume-from")) {
		return result, errors.New("--add-dir requires an agent launch")
	}
	if result.request.TrustAdditionalDirs && len(result.request.AdditionalDirectories) == 0 {
		return result, errors.New("--trust-additional-dirs requires --add-dir")
	}
	if id := result.request.CompactBeforeSend; id != "" && (result.request.Operation != "send" || result.request.Observe || result.request.FreshContext || !api.ValidUUID(id)) {
		return result, errors.New("--compact-before-send requires a new send and the offered context item")
	}
	if result.request.FreshContext && (result.request.Operation != "send" || result.request.Observe) {
		return result, errors.New("--fresh-context requires a new send")
	}
	if (len(result.request.ThreadReferences) != 0 || len(result.request.PullRequests) != 0) && (result.request.Operation != "send" || result.request.Observe ||
		!values.has("--id")) {
		return result, errors.New("context references require send with an explicit action id")
	}
	for _, op := range []string{"link", "unlink", "watch", "unwatch"} {
		if address, ok := values["--"+op]; ok {
			if result.request.Operation != "pull-requests" || result.request.PullRequestOperation != "" || !api.ValidUUID(result.request.ID) || values.has("--query") {
				return result, errors.New("choose one pull request action and provide its id")
			}
			result.request.PullRequestOperation, result.request.PullRequestReference = op, address
		}
	}
	if values.has("--watch-event") {
		if result.request.Operation != "pull-requests" || result.request.PullRequestOperation != "" || !api.ValidUUID(values["--watch-event"]) {
			return result, errors.New("--watch-event requires a saved watch record id")
		}
		result.request.PullRequestEvent = values["--watch-event"]
	}
	if values.has("--comment-history") || values.has("--select-remark") {
		if result.request.Operation != "pull-requests" || result.request.PullRequestOperation != "" || result.request.PullRequestEvent != "" || values.has("--query") || values.has("--id") {
			return result, errors.New("comment history and selection are separate pull request reads")
		}
		if values.has("--select-remark") {
			var key api.PullWatchSelection
			raw := values["--select-remark"]
			if values.has("--comment-history") || values.has("--cursor") || strictjson.Decode([]byte(raw), &key) != nil || !api.ValidUUID(key.Event) || !api.ValidSHA256(key.Version) || key.ID == "" || key.Kind == "" {
				return result, errors.New("--select-remark requires one exact {event,url,kind,id,version} selection")
			}
			result.request.PullRequestSelection = &key
		} else {
			result.request.PullRequestHistory = true
			result.request.PullRequestCursor = values["--cursor"]
			delete(values, "--cursor")
		}
	}
	if result.request.Operation == "pull-requests" && values.has("--until") {
		setting := values["--until"]
		if result.request.PullRequestOperation != "watch" || (setting != "checks" && setting != "merged") {
			return result, errors.New("use --watch URL --until checks|merged")
		}
		result.request.PullRequestUntil = setting
		delete(values, "--until")
	}
	if values.has("--query") {
		if result.request.Operation != "conversations" && result.request.Operation != "pull-requests" && result.request.Operation != "saved-conversations" {
			return result, errors.New("query is a conversations option")
		}
		result.request.Text = values["--query"]
	}
	if result.request.Operation == "workflow" {
		if len(operands) != 1 || operands[0] != "hooks" || (result.request.Machine == "") == (result.request.MachineID.String() == "") {
			return result, errors.New("workflow hooks requires one machine")
		}
		for key := range values {
			if key != "--config" && key != "--machine" && key != "--machine-id" && key != "--json" {
				return result, errors.New("unexpected workflow hooks option")
			}
		}
		return result, nil
	}
	if values.has("--confirm") && result.request.Operation != "lifecycle" {
		return result, errors.New("confirm is a lifecycle delete option")
	}
	if result.request.Operation == "saved-conversations" {
		if len(operands) != 0 || !result.json || result.request.MachineID.String() == "" || values["--profile"] == "" {
			return result, errors.New("saved-conversations needs a machine id, profile and --json")
		}
		for k := range values {
			switch k {
			case "--config", "--json", "--machine-id", "--profile", "--cwd", "--query", "--move", "--neighbor", "--visible":
			default:
				return result, errors.New("invalid saved-conversations option")
			}
		}
		q := api.AgentConversationsRequest{Profile: values["--profile"], CWD: values["--cwd"], Query: values["--query"], Shelf: "active"}
		if values.has("--move") || values.has("--neighbor") || values.has("--visible") {
			ids := strings.Split(values["--visible"], ",")
			if !api.ValidUUID(values["--move"]) || !api.ValidUUID(values["--neighbor"]) || len(ids) < 2 || len(ids) > 60 {
				return result, errors.New("choose two adjacent threads and the visible section ids")
			}
			for _, id := range ids {
				if !api.ValidUUID(id) {
					return result, errors.New("invalid visible thread id")
				}
			}
			q.Move = &api.ConversationMove{Thread: values["--move"], Neighbor: values["--neighbor"], Visible: ids}
		}
		result.request.SavedConversations = &q
		return result, nil
	}
	if values.has("--move") || values.has("--neighbor") || values.has("--visible") {
		return result, errors.New("move is a saved-conversations option")
	}
	if result.request.Operation == "lifecycle" {
		if len(operands) != 0 || !result.json || !api.ValidUUID(values["--thread-id"]) || result.request.MachineID.String() == "" {
			return result, errors.New("lifecycle needs --machine-id, --thread-id and --json")
		}
		for key := range values {
			switch key {
			case "--config", "--machine-id", "--thread-id", "--json", "--id", "--operation", "--until", "--turn", "--observe", "--confirm", "--order-key", "--previous-order-key", "--profile", "--expected-account", "--cwd", "--expected-triage", "--completed-revision", "--undo-of":
			default:
				return result, errors.New("invalid lifecycle option")
			}
		}
		result.request.Text, result.request.ID = values["--thread-id"], values["--id"]
		if values.has("--id") && !api.ValidUUID(result.request.ID) {
			return result, errors.New("invalid lifecycle action id")
		}
		if values.has("--operation") {
			q := api.AppLifecycleChange{
				Confirm: values.has("--confirm"), Operation: values["--operation"], Until: values["--until"],
				ExpectedLatestRunID: values["--turn"], ExpectedTriage: values["--expected-triage"],
				CompletedRevision: values["--completed-revision"], UndoOf: values["--undo-of"],
			}
			if values.has("--order-key") || values.has("--previous-order-key") {
				q.OrderKey, q.PreviousOrderKey = values["--order-key"], values["--previous-order-key"]
			}
			if values.has("--profile") || values.has("--expected-account") || values.has("--cwd") {
				q.Selection = &api.SavedConversationScope{Profile: values["--profile"], Account: values["--expected-account"], CWD: values["--cwd"]}
			}
			if !q.Valid() || result.request.ID == "" || values.has("--observe") {
				return result, errors.New("invalid lifecycle change")
			}
			result.request.Lifecycle = &q
		} else if values.has("--confirm") || values.has("--order-key") || values.has("--previous-order-key") || values.has("--expected-triage") || values.has("--completed-revision") || values.has("--undo-of") || values.has("--profile") || values.has("--expected-account") || values.has("--cwd") || values.has("--until") || values.has("--turn") || (result.request.ID != "") != values.has("--observe") {
			return result, errors.New("observe requires the original action id")
		}
		return result, nil
	}
	if values.has("--expected-triage") || values.has("--completed-revision") || values.has("--undo-of") || values.has("--order-key") || values.has("--previous-order-key") || values.has("--operation") || values.has("--until") {
		return result, errors.New("operation and until are lifecycle options")
	}
	if result.request.Operation == "project-action" {
		invalid := errors.New("choose one machine, one thread and one project action; mutations require --stdin")
		if len(operands) != 1 || !api.ValidUUID(values["--thread"]) || (result.request.Machine == "") == (result.request.MachineID.String() == "") {
			return result, invalid
		}
		for key := range values {
			switch key {
			case "--config", "--machine", "--machine-id", "--thread", "--stdin", "--json":
			default:
				return result, invalid
			}
		}
		verb := operands[0]
		if verb == "inspect" && result.stdin || verb != "inspect" && (!result.stdin || !slices.Contains([]string{"import", "save", "remove", "run"}, verb)) {
			return result, invalid
		}
		result.request.ContextID, result.request.ProjectAction = values["--thread"], verb
		return result, nil
	}
	if values.has("--thread") {
		return result, errors.New("--thread requires project-action")
	}
	if result.request.Operation == "worktree-layout" {
		err := result.worktreeLayoutOptions(operands, values)
		return result, err
	}
	if result.request.Operation == "workspace-trust" {
		err := result.workspaceTrustOptions(operands, values)
		return result, err
	}
	if result.request.Operation == "worktree-remove" {
		return result, result.worktreeRemovalOptions(operands, values)
	}
	if result.request.Operation == "capabilities" {
		if len(operands) != 0 || result.request.MachineID.String() == "" {
			return result, errors.New("choose one enrolled machine")
		}
		for key := range values {
			if key != "--config" && key != "--machine-id" && key != "--json" {
				return result, errors.New("option not supported by capabilities")
			}
		}
		result.json = true
		return result, nil
	}
	if values.has("--launch-id") {
		return result, errors.New("--launch-id is a workspace trust option")
	}
	switch result.request.Operation {
	case "reply":
		if len(operands) != 1 || result.request.Machine != "" || values.has("--ref") || result.stdin {
			return result, errors.New("reply takes one return address and reads stdin")
		}
		address, err := fleetclient.ParseReplyAddress(operands[0])
		if err != nil {
			return result, err
		}
		result.request.ReplyAddress, result.stdin = address, true
	case "list":
		if len(operands) != 0 {
			return result, errors.New("list takes no target")
		}
	case "start":
		if len(operands) > 1 {
			return result, errors.New("start accepts one optional name")
		}
		if len(operands) == 1 {
			result.request.Name = operands[0]
		}
	case "history":
		if len(operands) != 0 || !api.ValidUUID(values["--thread-id"]) || (values["--message-id"] != "" && !api.ValidUUID(values["--message-id"])) || result.request.MachineID.String() == "" || len(values["--cursor"]) > 4096 || !result.json {
			return result, errors.New("history needs its machine, thread id and --json")
		}
		result.request.Text, result.request.ContextID, result.request.ReferenceAfter = values["--thread-id"], values["--message-id"], values["--cursor"]
	case "reference-read":
		if len(operands) != 0 || !api.ValidUUID(values["--context-id"]) || !api.ValidUUID(values["--id"]) || result.request.MachineID.String() == "" || len(values["--cursor"]) > 4096 || !result.json {
			return result, errors.New("reference-read requires its original machine, message id, context id and --json")
		}
		result.request.ContextID, result.request.ReferenceAfter = values["--context-id"], values["--cursor"]
	case "result", "ack":
		if len(operands) != 1 || values.has("--id") ||
			(result.request.Machine == "") == (result.request.MachineID.String() == "") || !api.ValidUUID(operands[0]) {
			return result, errors.New("result and ack require a uuid and machine")
		}
		result.request.ID = operands[0]
		if text, ok := values["--after-attention"]; ok {
			n, err := strconv.Atoi(text)
			if err != nil || n < 0 || strconv.Itoa(n) != text || result.request.Operation != "result" {
				return result, errors.New("--after-attention takes a result's committed notice cursor")
			}
			result.request.AfterAttention = &n
		}
	case "info", "enter", "read", "export", "diff", "feedback", "side-chat", "switch", "send", "action", "answer", "keys", "text", "wait", "stop", "close", "group", "shell", "input-history", "workspace-reference", "draft-edit", "conversations", "pull-requests", "worktrees":
		if !values.has("--ref") {
			if len(operands) == 0 {
				return result, errors.New("missing target")
			}
			result.request.Handle = operands[0]
			operands = operands[1:]
		}
		switch result.request.Operation {
		case "send", "text":
			if result.stdin || result.request.Observe || len(result.attachments) != 0 {
				if len(operands) != 0 {
					return result, errors.New("stdin and positional text are exclusive")
				}
			} else {
				if len(operands) != 1 {
					return result, errors.New("send requires text or --stdin")
				}
				result.request.Text = operands[0]
			}
		case "keys":
			result.request.Keys = operands
		default:
			if len(operands) != 0 {
				return result, errors.New("extra operand")
			}
		}
	default:
		return result, errors.New("unknown command")
	}
	request := &result.request
	operation := request.Operation
	invalid := errors.New("invalid command arguments")
	result.diffEdits = values.has("--edits")
	if operation != "reference-read" && values.has("--context-id") {
		return result, invalid
	}
	if operation != "history" && (values.has("--thread-id") || values.has("--message-id")) {
		return result, invalid
	}
	if values.has("--item") {
		turn, item := values["--turn"], values["--item"]
		if operation != "info" || !result.json || request.Explain || values.has("--work-id") || !values.has("--conversation") || !values.has("--epoch") || !api.ValidReviewWorkID(turn) || !api.ValidReviewWorkID(item) {
			return result, invalid
		}
		request.Prompt = &api.ReviewBindingItem{Turn: turn, Item: item}
	} else if operation == "side-chat" {
		request.ThroughTurn = values["--turn"]
		if request.ThroughTurn != "" && !api.ValidReviewWorkID(request.ThroughTurn) {
			return result, invalid
		}
	} else {
		result.diffTurn = values["--turn"]
	}
	if operation != "reference-read" && operation != "history" {
		result.diffCursor = values["--cursor"]
	}
	if operation != "diff" && (result.diffEdits || result.diffTurn != "" || result.diffCursor != "") ||
		result.diffTurn != "" && (!result.diffEdits || !api.ValidReviewWorkID(result.diffTurn)) ||
		result.diffCursor != "" && (!values.has("--epoch") || !values.has("--conversation") || len(result.diffCursor) > 512) {
		return result, invalid
	}
	if result.lastResponse && operation != "export" || result.json && operation == "export" {
		return result, invalid
	}
	if (operation == "feedback") != (result.feedbackPath != "") || result.includeProviderLogs && operation != "feedback" {
		return result, invalid
	}
	if len(result.attachments) != 0 {
		if request.ID == "" || request.Observe || operation != "answer" && operation != "send" && operation != "action" || len(result.attachments) > api.ReviewAttachmentCount || operation == "answer" && len(result.attachments) > api.QuestionAttachmentCount {
			return result, invalid
		}
		for _, part := range result.attachments {
			if part.kind == "queue-part" && operation != "action" || operation == "action" && !result.stdin {
				return result, invalid
			}
		}
	}
	if epoch := values["--epoch"]; epoch != "" {
		if !api.ValidUUID(epoch) || operation != "export" && operation != "feedback" && operation != "diff" &&
			!(operation == "info" && (values.has("--work-id") || request.Prompt != nil)) &&
			(request.ID == "" || operation != "send" && operation != "action" && operation != "answer" && operation != "side-chat" && operation != "switch") {
			return result, invalid
		}
		request.Epoch = epoch
	}
	if parent := values["--parent-ref"]; parent != "" {
		ref, err := api.DecodeLifecycleReference(parent)
		exact, live := ref.(api.LiveTarget)
		if err != nil || !live || operation != "start" || result.delegate || request.ParentHandle != "" {
			return result, invalid
		}
		request.LiveParent = &exact
	}
	_, scopedID := api.ParseOperationKey(request.ID)
	liveOperation := (operation == "close" || operation == "shell" && request.Observe) && scopedID && !request.TerminalOnly
	if values.has("--id") && !liveOperation && (!api.ValidUUID(request.ID) && !((operation == "start" || operation == "side-chat") && scopedID) ||
		operation != "start" && operation != "send" && operation != "action" && operation != "answer" && operation != "draft-edit" && operation != "side-chat" && operation != "switch" && operation != "reference-read" && operation != "pull-requests") {
		return result, invalid
	}
	if operation == "side-chat" && !request.Observe && !scopedID {
		return result, errors.New("side chat requires the original scoped operation key")
	}
	if operation == "start" && request.ID != "" && !result.delegate && !scopedID {
		return result, errors.New("start requires a scoped operation key")
	}
	if operation == "start" && request.ParentHandle != "" {
		return result, errors.New("select an exact live parent with --parent-ref")
	}
	if request.ID != "" && (operation == "send" || operation == "action") {
		if len(result.attachments) == 0 && result.stdin == request.Observe || values.has("--reply-to") {
			return result, invalid
		}
		if operation == "send" && !request.Observe && request.Mode != "direct" && request.Mode != "queue" {
			return result, invalid
		}
	}
	request.ExpectedAccount = values["--expected-account"]
	request.ResumeFrom = values["--resume-from"]
	if values.has("--use-selected-login") {
		ownerStart := operation == "start" && request.ExpectedAccount == "" && !result.delegate &&
			!values.has("--parent-ref") && !values.has("--fork-from") && (values["--interface"] == string(api.LaunchManaged) ||
			request.ResumeFrom != "" || values["--interface"] == string(api.LaunchNative) && result.stdin &&
			request.Profile != "" && !values.has("--conversation") && request.ID == "")
		if !ownerStart && operation != "send" && operation != "answer" && operation != "close" || request.Observe {
			return result, invalid
		}
		request.Interactive = true
	}
	if request.ExpectedAccount != "" && (operation != "start" && operation != "switch" || request.ID == "" && request.DelegatedAssignment == nil ||
		request.Observe || values.has("--terminal") || !api.ValidSHA256(request.ExpectedAccount)) {
		return result, invalid
	}
	request.AnswerActionID = values["--action-id"]
	if values.has("--action-id") && (operation != "answer" || !api.ValidUUID(request.AnswerActionID)) {
		return result, invalid
	}
	if request.Mode != "" && (operation != "send" || request.ID == "" || request.Mode != "direct" && request.Mode != "queue") ||
		request.WantResult && (operation != "send" || request.ID == "" || request.Observe) ||
		request.Observe && (!values.has("--id") || result.stdin && operation != "answer") ||
		request.Objective != "" && (operation != "start" || request.ID == "" || request.Observe) ||
		operation == "action" && request.ID == "" ||
		operation == "answer" && (request.ID == "" || request.AnswerActionID == "" || request.Epoch == "" || !result.stdin && !request.Observe || values["--conversation"] == "" && values["--review-target"] == "") {
		return result, invalid
	}
	if argument := values["--conversation"]; argument != "" {
		var conversation api.ReviewConversation
		managedWrite := values.has("--id") && (operation == "start" || operation == "send" || operation == "action" || operation == "answer")
		scopedRead := operation == "export" || operation == "feedback" || operation == "diff" || operation == "info" && (values.has("--work-id") || request.Prompt != nil)
		if !managedWrite && !scopedRead ||
			operation == "start" && request.Observe || len(argument) > 4096 ||
			strictjson.Decode([]byte(argument), &conversation) != nil ||
			(conversation.Provider != "Codex" && conversation.Provider != "Claude" && conversation.Provider != "Antigravity") ||
			!api.ValidSHA256(conversation.Account) || conversation.Thread == "" ||
			operation == "start" && !api.ValidAgentThread(conversation.Thread) {
			return result, invalid
		}
		request.Conversation = &conversation
	}
	if candidate := values["--fork-from"]; candidate != "" {
		var source api.AgentConversation
		if operation != "start" || !request.NewWorktree || request.ID == "" || request.CWD == "" ||
			request.Conversation != nil || request.RestoreArchive || request.Observe || values.has("--terminal") ||
			len(candidate) > 4096 || strictjson.Decode([]byte(candidate), &source) != nil ||
			(source.Provider != "Codex" && source.Provider != "Claude") || !api.ValidSHA256(source.Account) || !api.ValidUUID(source.Thread) {
			return result, invalid
		}
		request.ForkFrom = &source
	}
	if operation == "feedback" && (request.Conversation == nil) != (request.Epoch == "") {
		return result, invalid
	}
	if request.Scratch && (operation != "start" || values.has("--cwd") || request.NewWorktree || values.has("--terminal") ||
		request.Conversation != nil || request.ForkFrom != nil || request.Observe || request.ResumeFrom != "") {
		return result, invalid
	}
	if (request.WorktreeBranch != "" || request.WorktreeBaseRef != "") && !request.NewWorktree {
		return result, invalid
	}
	if request.NewWorktree && (operation != "start" && operation != "switch" || request.Conversation != nil || request.Observe || values.has("--terminal")) {
		return result, invalid
	}
	if request.RestoreArchive && (operation != "start" || request.Conversation == nil ||
		request.CWD == "" || result.stdin || values.has("--terminal")) {
		return result, invalid
	}
	if scope := values["--history-scope"]; values.has("--history-scope") {
		if operation != "input-history" || scope != "project" && scope != "session" {
			return result, invalid
		}
		request.HistoryScope = scope
	}
	if work := values["--work-id"]; work != "" {
		if operation != "info" && operation != "export" && !(operation == "diff" && result.diffEdits) ||
			request.Explain || request.Conversation == nil && operation != "diff" || !api.ValidReviewWorkID(work) {
			return result, invalid
		}
		request.WorkID = work
	}
	if (result.delegate || request.ParentHandle != "") && (operation != "start" || result.delegate && request.ParentHandle != "") {
		return result, errors.New("--delegate and --parent are exclusive start options")
	}
	if request.ParentHandle != "" && !api.ValidSessionHandle(request.ParentHandle) {
		return result, errors.New("invalid parent handle")
	}
	if values.has("--terminal") && operation != "start" {
		return result, errors.New("terminal option is start-only")
	}
	if request.MachineID.String() != "" && operation != "start" && operation != "result" && operation != "ack" && operation != "reference-read" && operation != "history" {
		return result, invalid
	}
	if request.UsageLimits && (operation != "info" || request.WorkID != "") || request.TerminalOnly && operation != "close" || request.Explain && operation != "info" || (request.State != "" || request.WaitTimeout != 0) && operation != "wait" {
		return result, errors.New("option not supported by command")
	}
	if operation == "wait" {
		if request.State == "" {
			request.State = "idle"
		}
		if request.WaitTimeout == 0 {
			request.WaitTimeout = time.Minute
		}
	}
	if mode, provided := values["--interface"]; provided {
		if operation != "start" || !api.LaunchMode(mode).Valid() || request.ResumeFrom != "" || request.Observe || values.has("--terminal") {
			return result, errors.New("choose --interface native or managed for a new agent session")
		}
		request.Interface = api.LaunchMode(mode)
	}
	if operation == "start" {
		if result.delegate && result.stdin && request.Interface == "" {
			request.Interface = api.LaunchManaged
		}
		if result.delegate && result.stdin && request.Interface == api.LaunchNative && request.DelegatedAssignment == nil {
			return result, errors.New("native task delegation requires --native-assignment")
		}
		if !values.has("--terminal") && !request.Observe && request.ResumeFrom == "" && !request.Interface.Valid() {
			return result, errors.New("choose --interface native or managed")
		}
		request.Kind = fleetclient.LaunchAgent
		if values.has("--terminal") {
			request.Kind = fleetclient.LaunchTerminal
			if result.stdin || request.Model != nil || request.Effort != nil {
				return result, errors.New("terminal start rejects initial prompt and provider options")
			}
		}
	}
	if argument := values["--group"]; argument != "" {
		if operation != "list" && operation != "start" || values.has("--unassigned") {
			return result, errors.New("group option not supported")
		}
		label, err := group.ParseDraft(argument)
		if err != nil || label.IsUnassigned() {
			return result, errors.New("invalid group")
		}
		if operation == "list" {
			request.GroupFilter = &label
		} else {
			request.Group = label
		}
	}
	if values.has("--unassigned") {
		if operation != "list" {
			return result, errors.New("unassigned is list-only")
		}
		request.GroupFilter = new(group.Label)
	}
	if operation == "group" {
		if values.has("--set") == values.has("--clear") {
			return result, errors.New("choose set or clear")
		}
		if values.has("--set") {
			label, err := group.ParseDraft(values["--set"])
			if err != nil || label.IsUnassigned() {
				return result, errors.New("invalid group")
			}
			request.Group = label
		}
	} else if values.has("--set") || values.has("--clear") {
		return result, errors.New("assignment option not supported")
	}
	if (operation == "input-history" || operation == "workspace-reference" || operation == "draft-edit") &&
		(!result.stdin || !result.json || operation == "draft-edit" && request.ID == "") {
		return result, invalid
	}
	if result.stdin && operation != "input-history" && operation != "workspace-reference" && operation != "draft-edit" && operation != "send" && operation != "text" && operation != "start" && operation != "reply" && operation != "action" && operation != "answer" && operation != "ack" && operation != "feedback" ||
		result.json && operation == "enter" {
		return result, errors.New("option not supported by command")
	}
	// Combinations the option loop admits; parse is the only request validator.
	if argument := values["--reply-to"]; argument != "" {
		ref, err := fleetclient.DecodeReference(argument)
		if err != nil || (operation != "send" && !(operation == "start" && result.stdin)) {
			return result, invalid
		}
		request.ReplyTo = ref
	}
	argument := values["--ref"]
	requiresLiveTarget := operation == "enter" || operation == "close" || operation == "shell"
	acceptsLiveTarget := requiresLiveTarget || slices.Contains([]string{"info", "read", "wait", "send", "text", "keys", "stop", "side-chat"}, operation)
	if argument == "" && acceptsLiveTarget && strings.HasPrefix(request.Handle, "s2.") {
		argument, request.Handle = request.Handle, ""
	}
	if strings.HasPrefix(argument, "s2.") && acceptsLiveTarget {
		ref, err := api.DecodeLifecycleReference(argument)
		target, ok := ref.(api.LiveTarget)
		if err != nil || !ok || request.Machine != "" || request.Handle != "" {
			return result, invalid
		}
		result.live = &target
	} else if argument != "" {
		ref, err := fleetclient.DecodeReference(argument)
		if err != nil || operation == "list" || operation == "start" || operation == "result" || operation == "ack" || request.Machine != "" {
			return result, invalid
		}
		request.Ref = ref
	} else if operation != "list" && operation != "start" && operation != "reply" && operation != "result" && operation != "ack" && operation != "reference-read" && operation != "history" {
		if !api.ValidSessionHandle(request.Handle) {
			return result, invalid
		}
	}
	if requiresLiveTarget && result.live == nil {
		return result, errors.New("select the session again using its current reference")
	}
	if request.ResumeFrom != "" && operation != "start" {
		return result, invalid
	}
	if argument := values["--review-target"]; argument != "" {
		var target api.ReviewTarget
		if operation != "send" && operation != "side-chat" && operation != "switch" && operation != "answer" || request.ID == "" || request.Epoch == "" ||
			len(argument) > 4096 || strictjson.Decode([]byte(argument), &target) != nil ||
			!api.ValidPeerForeground(target.Foreground) || !api.ValidSHA256(target.Account) ||
			target.Profile == "" || target.Thread == "" {
			return result, invalid
		}
		request.ReviewTarget = &target
	}
	if environmentID := values["--environment-id"]; environmentID != "" {
		if operation != "side-chat" || !api.ValidConversationID(environmentID) {
			return result, invalid
		}
		request.EnvironmentID = environmentID
	}
	if request.MaxBytes != 0 && operation != "read" || (request.Profile != "" || request.CWD != "" || request.Model != nil || request.Effort != nil) && operation != "start" && operation != "switch" {
		return result, invalid
	}
	switch operation {
	case "switch":
		changingProvider := request.Profile != "" || request.Model != nil || request.Effort != nil
		if request.ID == "" || (request.Epoch == "") != (request.ReviewTarget == nil) || request.CWD != "" {
			return result, invalid
		}
		switch {
		case request.NewWorktree && (request.WorktreeBranch == "" || changingProvider):
			return result, invalid
		case request.Observe && changingProvider:
			return result, invalid
		case !request.Observe && !request.NewWorktree && request.Profile == "":
			return result, invalid
		}
	case "side-chat":
		if request.ID == "" || (request.Epoch == "") != (request.ReviewTarget == nil) {
			return result, invalid
		}
	case "start":
		if (request.Machine != "") == (request.MachineID.String() != "") {
			return result, invalid
		}
		if request.ResumeFrom != "" {
			prior, scopedPrior := api.ParseOperationKey(request.ResumeFrom)
			body := request.AgentLaunch()
			body.ResumeFrom = prior.ID
			if request.ID == "" || request.Observe || result.stdin || request.Kind != fleetclient.LaunchAgent ||
				request.Name != "" || request.Objective != "" || !request.Group.IsUnassigned() || request.ParentHandle != "" ||
				result.delegate || !scopedPrior || request.ResumeFrom == request.ID || !body.ValidExactResume("") {
				return result, invalid
			}
		} else if request.Observe {
			if request.Kind != fleetclient.LaunchAgent || request.Profile != "" || request.CWD != "" ||
				request.Model != nil || request.Effort != nil || request.Name != "" ||
				!request.Group.IsUnassigned() || request.ParentHandle != "" {
				return result, invalid
			}
		} else if request.Kind == fleetclient.LaunchTerminal && request.Profile != "" ||
			request.Profile == "" && (result.delegate || request.Conversation != nil || request.ForkFrom != nil) ||
			request.ID != "" && (request.Kind != fleetclient.LaunchAgent || result.stdin && request.DelegatedAssignment == nil) {
			return result, invalid
		}
	case "send", "text":
		valid := api.ValidTerminalText(request.Text)
		if request.Operation == "send" {
			valid = api.ValidPromptText(request.Text) && (api.TrimPromptText(request.Text) != "" || len(result.attachments) != 0 || len(request.PullRequests) != 0)
		}
		if !result.stdin && !request.Observe && !valid {
			return result, invalid
		}
	case "keys":
		if !api.ValidTerminalKeyCount(len(request.Keys)) {
			return result, invalid
		}
		for _, key := range request.Keys {
			if tmux.KeyName(key) == "" {
				return result, invalid
			}
		}
	case "wait":
		if request.State != "idle" && request.State != "working" && request.State != "needs-input" {
			return result, invalid
		}
	}
	return result, nil
}

func terminalFile(stream any) *os.File {
	file, ok := stream.(*os.File)
	if ok && term.IsTerminal(int(file.Fd())) {
		return file
	}
	return nil
}

// waitStatus returns a stop function that joins a started terminal write.
func waitStatus(stdout, stderr io.Writer, message string) func() {
	if terminalFile(stdout) == nil || terminalFile(stderr) == nil {
		return func() {}
	}
	return delayedStatus(stderr, message)
}

func delayedStatus(stderr io.Writer, message string) func() {
	printed := make(chan struct{})
	status := time.AfterFunc(75*time.Millisecond, func() {
		fmt.Fprintln(stderr, message)
		close(printed)
	})
	return func() {
		if status.Stop() {
			close(printed)
		}
		<-printed
	}
}

func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(args) > 0 && args[0] == "notifications" {
		return runNotifications(ctx, args[1:], stdout, stderr)
	}
	parsed, err := parse(args)
	if err != nil {
		// Find --json even when an earlier invalid option stopped parsing.
		for _, arg := range args {
			if arg == "--" {
				break
			}
			if arg == "--json" || strings.HasPrefix(arg, "--json=") {
				parsed.json = true
			}
		}
		if parsed.json {
			encoded, _ := fleetclient.Failed("invalid_input", "not_sent").Encode("")
			stdout.Write(encoded)
		} else {
			fmt.Fprintf(stderr, "invalid input: %s\nuse skid --help for commands and examples\n", err)
		}
		return 2
	}
	if parsed.help != "" {
		return parsed.help.Print(stdout)
	}
	if (parsed.request.Assignment != nil || parsed.request.DelegatedAssignment != nil) && (parsed.request.Model != nil || parsed.request.Effort != nil) {
		return render(parsed, fleetclient.Failed("selection_unqualified", "not_sent"), stdout, stderr)
	}
	if parsed.request.Operation == "" || parsed.request.Operation == "enter" {
		if terminalFile(stdin) == nil || terminalFile(stdout) == nil {
			io.WriteString(stderr, "skid browser and enter require stdin and stdout ttys; use skid list\nuse skid --help for commands and examples\n")
			return 2
		}
	}
	if parsed.stdin {
		limit := api.MaximumTerminalTextBytes
		switch parsed.request.Operation {
		case "ack":
			limit = fleetclient.MaximumManagedResultBytes
		case "answer":
			limit = api.QuestionAnswerWireLimit
		case "send", "reply", "start", "action", "draft-edit":
			limit = api.PromptWireLimit
		case "workspace-reference", "worktree-remove", "worktree-layout", "project-action":
			limit = fleetclient.MaximumInputBytes
		case "input-history":
			limit = api.ReviewInputHistoryQueryLimit
		}
		if parsed.request.Assignment != nil || parsed.request.DelegatedAssignment != nil {
			limit = api.AssignmentInputLimit
		}
		text, err := io.ReadAll(io.LimitReader(stdin, int64(limit)+1))
		if err != nil {
			return render(parsed, fleetclient.Failed("input_unavailable", "not_sent"), stdout, stderr)
		}
		if len(text) > limit {
			return render(parsed, fleetclient.Failed("input_limit", "not_sent"), stdout, stderr)
		}
		parsed.request.Text = string(text)
		valid := api.ValidTerminalText(parsed.request.Text) || len(text) == 0 && len(parsed.attachments) != 0
		switch parsed.request.Operation {
		case "action":
			var action api.ReviewAction
			valid = strictjson.Decode(text, &action) == nil && action.Operation != "" && (valid ||
				action.Operation == "queue.edit" && len(text) <= api.PromptWireLimit)
		case "send", "reply", "start":
			if !api.ValidPromptString(parsed.request.Text) {
				return render(parsed, fleetclient.Failed("invalid_input", "not_sent"), stdout, stderr)
			}
			if !api.ValidPromptText(parsed.request.Text) {
				return render(parsed, fleetclient.Failed("input_limit", "not_sent"), stdout, stderr)
			}
			valid = api.TrimPromptText(parsed.request.Text) != "" || len(parsed.attachments) != 0 || len(parsed.request.PullRequests) != 0
		case "ack", "answer", "workspace-trust", "draft-edit", "workspace-reference", "worktree-remove", "worktree-layout", "project-action":
			valid = len(text) > 0
		case "input-history":
			valid = true // The fleet read validates even an empty query.
		}
		if !valid {
			return render(parsed, fleetclient.Failed("invalid_input", "not_sent"), stdout, stderr)
		}
	}
	if a := parsed.request.Assignment; a != nil && parsed.stdin {
		var in struct {
			Brief                      string               `json:"brief"`
			Grant                      api.DelegationModes  `json:"grant"`
			OwnConversationTaskControl bool                 `json:"ownConversationTaskControl"`
			Files                      []api.AssignmentFile `json:"files"`
			Billing                    string               `json:"billing"`
		}
		if strictjson.Decode([]byte(parsed.request.Text), &in) != nil {
			return render(parsed, fleetclient.Failed("invalid_input", "not_sent"), stdout, stderr)
		}
		a.Brief, a.Grant, a.OwnConversationTaskControl, a.Files, a.Billing = in.Brief, in.Grant, in.OwnConversationTaskControl, in.Files, in.Billing
		parsed.request.Text = ""
		if body := parsed.request.AgentLaunch(); !body.ValidAssignment(parsed.request.ID) {
			return render(parsed, fleetclient.Failed("invalid_input", "not_sent"), stdout, stderr)
		}
	}
	if parsed.request.DelegatedAssignment != nil {
		// A delegated agy task inherits the parent's grant; stdin names the rest.
		var in struct {
			Brief                      string               `json:"brief"`
			OwnConversationTaskControl bool                 `json:"ownConversationTaskControl"`
			Files                      []api.AssignmentFile `json:"files"`
			Billing                    string               `json:"billing"`
		}
		if strictjson.Decode([]byte(parsed.request.Text), &in) != nil || api.TrimPromptText(in.Brief) == "" || !api.ValidPromptText(in.Brief) || !in.OwnConversationTaskControl || in.Files == nil || in.Billing != "included" {
			return render(parsed, fleetclient.Failed("invalid_input", "not_sent"), stdout, stderr)
		}
		if reason := api.NativeBriefRefusal(in.Brief); reason != "" {
			return render(parsed, fleetclient.Failed(reason, "not_sent"), stdout, stderr)
		}
		parsed.request.Text = in.Brief
		parsed.request.DelegatedAssignment = &api.DelegatedAssignment{OwnConversationTaskControl: in.OwnConversationTaskControl, Files: in.Files, Billing: in.Billing}
	}
	messageQuestion := false
	if parsed.request.Operation == "answer" && len(parsed.attachments) > 0 {
		var form struct {
			ResponseMode string `json:"responseMode"`
		}
		messageQuestion = json.Unmarshal([]byte(parsed.request.Text), &form) == nil && form.ResponseMode == "message"
	}
	for index, source := range parsed.attachments {
		if source.kind == "queue-part" {
			n, err := strconv.Atoi(source.path)
			if err != nil || n < 0 || n >= api.ReviewAttachmentCount {
				return render(parsed, fleetclient.Failed("invalid_attachment", "not_sent"), stdout, stderr)
			}
			if parsed.request.QueueParts == nil {
				parsed.request.QueueParts = make(map[int]int)
			}
			parsed.request.QueueParts[index] = n
			continue
		}
		var attachment *fleetclient.ReviewAttachmentFile
		var err error
		if parsed.request.Operation == "answer" && !messageQuestion && source.kind != "attach" {
			if source.kind != "file" {
				return render(parsed, fleetclient.Failed("invalid_attachment", "not_sent"), stdout, stderr)
			}
			attachment, err = fleetclient.OpenQuestionAttachment(source.path)
		} else {
			attachment, err = fleetclient.OpenReviewAttachment(source.path, source.kind)
		}
		if err != nil {
			return render(parsed, fleetclient.Failed("invalid_attachment", "not_sent"), stdout, stderr)
		}
		defer attachment.Close()
		parsed.request.Attachments = append(parsed.request.Attachments, attachment)
	}
	stopStatus := func() {}
	switch op := parsed.request.Operation; {
	case (op == "list" || op == "info") && !parsed.json:
		stopStatus = waitStatus(stdout, stderr, "waiting for session data...")
	case op == "saved-conversations":
		stopStatus = delayedStatus(stderr, "reading saved chats…")
	case op == "start" && (parsed.request.Conversation != nil || parsed.request.ResumeFrom != ""):
		stopStatus = delayedStatus(stderr, "opening saved chat…")
	case op == "start":
		stopStatus = delayedStatus(stderr, "starting on selected host…")
	}
	report := func(result fleetclient.Result) int {
		stopStatus()
		return render(parsed, result, stdout, stderr)
	}
	config, client, err := openFleet(parsed.config)
	if err != nil {
		return report(fleetclient.Failed("configuration_invalid", "not_sent"))
	}
	client.LegacyStatus = parsed.json && !parsed.screenStatus
	if parsed.request.Operation == "" {
		return launchBrowser(ctx, config, stdin.(*os.File), stdout.(*os.File), stderr)
	}
	parsed.machines = client.Machines()
	if parsed.request.Operation == "capabilities" {
		bounded, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
		defer cancel()
		caps, err := client.LifecycleCapabilities(bounded, parsed.request.MachineID.String())
		if err != nil {
			return report(fleetclient.Failed("host_scope_unavailable", "not_sent"))
		}
		return report(fleetclient.Result{OK: true, Value: caps})
	}
	if parsed.recovery != nil {
		defer stopStatus()
		bounded, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
		defer cancel()
		host := parsed.request.MachineID.String()
		if host == "" {
			for _, m := range parsed.machines {
				if m.Label == parsed.request.Machine {
					if host != "" {
						return report(fleetclient.Failed("machine_ambiguous", "not_sent"))
					}
					host = m.Handle
				}
			}
		}
		if host == "" {
			return report(fleetclient.Failed("machine_unknown", "not_sent"))
		}
		key, _ := api.ParseOperationKey(parsed.request.ID)
		caps, err := client.LifecycleCapabilities(bounded, host)
		if err != nil {
			return lifecycleCLIreply(parsed, stdout, stderr, false, nil, key.String(), err)
		}
		if caps.StoreIncarnation != key.Incarnation {
			return lifecycleCLIreply(parsed, stdout, stderr, false, nil, key.String(), errors.New("host store changed; reload this session"))
		}
		if parsed.request.Operation == "close" {
			r, err := client.DiscardRecovery(bounded, caps, key, *parsed.recovery)
			return lifecycleCLIreply(parsed, stdout, stderr, err == nil && r.Phase == "closed", r, key.String(), err)
		}
		r, err := client.ResolveRecovery(bounded, caps, key, *parsed.recovery, *parsed.request.Conversation)
		return lifecycleCLIreply(parsed, stdout, stderr, err == nil && r.Phase == api.LaunchOpened, r, key.String(), err)
	}
	if parsed.live != nil {
		stopStatus()
		if parsed.request.Operation == "shell" {
			return lifecycleCLIshell(ctx, client, parsed, stdout, stderr)
		}
		if parsed.request.Operation == "enter" {
			if raw, ok := fleetclient.RawTerminalForLive(*parsed.live); ok && parsed.shellPane == "" {
				fmt.Fprintln(stderr, "connecting to terminal · ctrl+] then d leaves")
				result := terminalclient.Run(ctx, client, raw, stdin.(*os.File), stdout.(*os.File))
				if result.NotificationErr != nil {
					fmt.Fprintln(stderr, "notifications unavailable")
				}
				if err := errors.Join(result.Err, result.RestoreErr); err != nil {
					fmt.Fprintln(stderr, err)
					return 1
				}
				return 0
			}
			if _, managed := parsed.live.Binding.(api.ManagedBinding); managed && parsed.shellPane == "" {
				view := fleetclient.ObservedLifecycleLaunch(*parsed.live, "", "", "")
				if err := sessionui.RunManaged(ctx, client, view.Session, stdin.(*os.File), stdout.(*os.File)); err != nil {
					fmt.Fprintln(stderr, err)
					return 1
				}
				return 0
			}
			fmt.Fprintln(stderr, "select the exact pane from the browser")
			return 1
		}
		if parsed.request.Operation == "close" {
			return lifecycleCLIclose(ctx, client, parsed, stdin, stdout, stderr)
		}
		bounded, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
		err := client.RequireLiveTarget(bounded, *parsed.live)
		cancel()
		if err != nil {
			return report(fleetclient.Failed("SessionIdentityMismatch", "not_sent"))
		}
		if raw, ok := fleetclient.RawTerminalForLive(*parsed.live); ok {
			parsed.request.Ref = raw.Reference
		} else if binding, ok := parsed.live.Binding.(api.ManagedBinding); ok {
			if parsed.request.Epoch != "" && parsed.request.Epoch != binding.Epoch {
				return report(fleetclient.Failed("SessionIdentityMismatch", "not_sent"))
			}
			parsed.request.Ref = fleetclient.Reference{Machine: parsed.live.Address.Host, ConversationID: binding.Conversation}
			parsed.request.Epoch = binding.Epoch
		}
	}
	if parsed.request.Operation == "worktree-remove" {
		return report(parsed.worktreeRemoval(ctx, client))
	}
	if parsed.request.Operation == "feedback" {
		result := client.SaveFeedback(ctx, parsed.request, parsed.feedbackPath, parsed.includeProviderLogs)
		if parsed.json || !result.OK {
			return report(result)
		}
		return 0
	}
	if parsed.request.Operation == "export" {
		ref, failure := client.ResolveTerminal(ctx, parsed.request)
		if failure == nil {
			_, failure = client.ExportTranscriptAtEpoch(ctx, ref, parsed.request.Conversation, parsed.request.WorkID, parsed.request.Epoch, parsed.lastResponse, stdout)
		}
		if failure != nil {
			return report(fleetclient.Result{Error: failure})
		}
		return 0
	}
	if parsed.request.Operation == "diff" {
		return runDiff(ctx, client, parsed, stdout, stderr, report)
	}
	if parsed.delegate {
		source, err := delegateParent(ctx, client)
		if err != nil {
			return report(fleetclient.Failed("ParentUnavailable", "not_sent"))
		}
		ref := source.SessionRef()
		parsed.request.Parent = &ref
		parsed.request.PeerSource = source
		parsed.request.Delegate = parsed.request.Kind == fleetclient.LaunchAgent && (parsed.request.Text != "" || parsed.request.Observe)
		if !parsed.request.Delegate {
			target, err := liveDelegateParent(ctx, client, source)
			if err != nil {
				return report(fleetclient.Failed("ParentUnavailable", "not_sent"))
			}
			parsed.request.Parent, parsed.request.LiveParent = nil, &target
		}
	}
	if parsed.request.ID == "" {
		preparePeer(ctx, &parsed.request, client)
	}
	return report(client.Execute(ctx, parsed.request))
}

func render(command command, result fleetclient.Result, stdout, stderr io.Writer) int {
	operation := command.request.Operation
	if operation == "read" && result.OK && !command.json {
		value := result.Value.(api.ReadResult)
		fmt.Fprintf(stderr, "target: %s; source: %s; scope: %s; truncated: %t\n", targetText(command.request, command.machines), value.Source, value.Scope, value.Truncated)
		if _, err := io.WriteString(stdout, value.Text); err != nil {
			return 1
		}
		return 0
	}
	encoded, err := result.Encode(operation)
	if err != nil {
		dispatch := "not_sent"
		switch operation {
		case "send", "text", "keys", "stop", "close", "shell", "group":
			dispatch = "unknown"
		}
		if operation == "workspace-trust" && command.request.TrustVerb == "grant" ||
			operation == "worktree-layout" && command.request.LayoutVerb != "inspect" ||
			operation == "project-action" && command.request.ProjectAction != "inspect" ||
			(operation == "worktree-remove" || operation == "side-chat") && !command.request.Observe {
			dispatch = "unknown"
		}
		result = fleetclient.Failed("output_limit", dispatch)
		if operation == "worktree-remove" {
			result.Error.ActionID = command.request.ID
		}
		encoded, err = result.Encode(operation)
	}
	if command.json {
		if err != nil {
			return 1
		}
		if _, err := stdout.Write(encoded); err != nil {
			return 1
		}
		if receipt, ok := result.Value.(api.AgentWorktreeRemovalReceipt); ok &&
			receipt.State != "applied" && receipt.State != "observed" {
			return 1
		}
		return result.ExitCode(operation)
	}
	if !result.OK {
		reportFailure(stderr, *result.Error, command.request, command.machines)
		if operation == "side-chat" && result.Error.Dispatch == "unknown" && !result.Error.Target.IsZero() {
			fmt.Fprintf(stderr, "observe with skid side-chat --ref %s --id %s --observe\n", result.Error.Target.Encode(), command.request.ID)
			return 1
		}
		if operation == "worktree-remove" {
			if result.Error.Dispatch == "unknown" {
				command.showRemovalObservation(stderr)
			}
			return 1
		}
		if result.Error.ActionID != "" {
			fmt.Fprintln(stderr, "input id:", result.Error.ActionID)
			if !result.Error.Target.IsZero() {
				fmt.Fprintln(stderr, "target ref:", result.Error.Target.Encode())
			}
		}
		return 1
	}
	if receipt, ok := result.Value.(api.AgentWorktreeRemovalReceipt); ok {
		command.showRemovalReceipt(stdout, receipt)
		if receipt.State == "applied" || receipt.State == "observed" {
			return 0
		}
		return 1
	}
	if operation == "workspace-trust" || operation == "worktree-layout" {
		if _, err := stdout.Write(encoded); err != nil {
			return 1
		}
		return result.ExitCode(operation)
	}
	var human bytes.Buffer
	output := stdout
	stdout = &human
	_, managedReceipt := result.Value.(api.ReviewReceipt)
	if value, ok := result.Value.(fleetclient.StartResult); ok && value.NativeTaskAdmitted {
		fmt.Fprintf(output, "native task admitted: %s (%s)\ninput id: %s\nprompt: %s\n", value.LaunchID, value.Task, value.InputID, value.Prompt)
		return result.ExitCode(operation)
	}
	if command.request.ID != "" || managedReceipt {
		switch value := result.Value.(type) {
		case fleetclient.ManagedSideChat:
			if value.Handle != "" {
				fmt.Fprintln(output, value.Handle)
				break
			}
			fmt.Fprintln(output, "side chat", value.State)
			if value.Reason != "" {
				fmt.Fprintln(output, displaytext.SingleLine(value.Reason))
			}
			if value.State != "refused" {
				source := value.SideChatFrom.Target
				ref := fleetclient.Reference{Machine: source.Session.Machine, TmuxID: source.Session.TmuxID, IdentityToken: source.Session.IdentityToken, PaneID: source.PaneID}
				fmt.Fprintf(stderr, "observe with skid side-chat --ref %s --id %s --observe\n", ref.Encode(), value.AsideID)
			}
		case fleetclient.ManagedLaunch:
			fmt.Fprintln(output, value.State)
			if value.Handle != "" {
				fmt.Fprintln(output, value.Handle)
			} else if value.Message != "" {
				fmt.Fprintln(output, value.Message)
			} else if value.Reason != "" {
				fmt.Fprintln(output, value.Reason)
			}
			if value.FirstInput != nil {
				fmt.Fprintf(output, "input %s: %s\n", value.FirstInput.InputID, value.FirstInput.State)
				if value.FirstInput.Saved != nil {
					fmt.Fprintln(output, "saved conversation:", value.FirstInput.Saved.Conversation.Thread)
				}
				if value.FirstInput.Reason != "" {
					fmt.Fprintln(output, displaytext.SingleLine(value.FirstInput.Reason))
				}
			} else if value.FirstInputID != "" {
				fmt.Fprintf(output, "input %s: receipt unavailable\n", value.FirstInputID)
			}
			if value.AdmissionFailure != nil {
				fmt.Fprintln(stderr, value.AdmissionFailure.Code)
			}
			if !value.InspectionRef.IsZero() {
				fmt.Fprintf(output, "inspect terminal with: skid enter --ref %s\n", value.InspectionRef.Encode())
			}
			if value.State == "claimed" || value.State == "unknown" {
				fmt.Fprintf(stderr, "observe with: skid start --machine-id %s --id %s --observe\n", value.Machine, value.LaunchID)
			}
		case api.WorkflowHooks:
			for _, hook := range value.Hooks {
				fmt.Fprintf(output, "%s %s %s\n", hook.Workflow, hook.Name, hook.Path)
			}
		case api.ReviewReceipt:
			fmt.Fprintln(output, value.State)
			if command.request.ID == "" {
				fmt.Fprintln(output, "input id:", value.ActionID)
			}
			if api.ValidUUID(value.SavedForkRoot) {
				fmt.Fprintln(output, "saved fork", value.SavedForkRoot)
			}
			if value.Reason != "" {
				fmt.Fprintln(output, displaytext.NativeActionReason(value.Reason))
			}
		case api.ReviewInteractionReceipt:
			label := "answer " + value.State
			switch value.State {
			case "claimed":
				label += " · check the original receipt with --observe"
			case "recorded":
				label += " · full response unconfirmed"
			case "submitted":
				label += " · native response written"
			case "closed":
				label = "answer recorded · native request closed before submission"
			case "unknown":
				label += " · check the original receipt with --observe"
			case "refused":
				label += " · " + displaytext.SingleLine(value.Reason)
			}
			if value.WinnerActionID != "" && value.WinnerActionID != value.ActionID {
				label += " · won by action " + value.WinnerActionID
			}
			fmt.Fprintf(output, "%s · action %s\n", label, value.ActionID)
		case fleetclient.ManagedResult:
			if _, err := io.WriteString(output, value.Answer); err != nil {
				return 1
			}
		default:
			fmt.Fprintln(output, "acknowledged")
		}
		return result.ExitCode(operation)
	}
	switch operation {
	case "worktrees":
		for _, checkout := range result.Value.(fleetclient.SessionWorktreePool).Worktrees {
			fmt.Fprintf(stdout, "%s  %s", displaytext.SingleLine(checkout.Root), checkout.State)
			if checkout.Owner != nil {
				fmt.Fprintf(stdout, "  %s  %s", checkout.Owner.Conversation.Thread, displaytext.SingleLine(checkout.Owner.Name))
			}
			fmt.Fprintln(stdout)
		}
	case "pull-requests":
		page := result.Value.(api.ThreadPullRequests)
		for _, src := range page.Sources {
			for _, r := range src.Event.Remarks {
				fmt.Fprintf(stdout, "%s  %s  %s\n  %s\n  %s\n", displaytext.SingleLine(r.Author), displaytext.SingleLine(r.At), displaytext.SingleLine(r.URL), displaytext.SingleLine(r.Excerpt), displaytext.SingleLine(r.Version))
			}
		}
		if page.NextCursor != "" {
			fmt.Fprintln(stdout, "next cursor", displaytext.SingleLine(page.NextCursor))
		}
		if pr := page.Selected; pr != nil {
			for line := range strings.SplitSeq(pr.Prompt(), "\n") {
				fmt.Fprintln(stdout, displaytext.SingleLine(line))
			}
		}
		for _, link := range page.Linked {
			label := "details unavailable"
			if link.Snapshot != nil {
				label = displaytext.SingleLine(link.Snapshot.Title)
			}
			if link.WatchUntil != "" {
				label += " · watching " + link.WatchUntil
			}
			fmt.Fprintf(stdout, "linked  #%d  %s  %s\n", link.Number, label, link.URL)
			if event := link.LastEvent; event != nil {
				fmt.Fprintf(stdout, "  %s  %s\n", event.At, strings.Join(event.Kinds, ", "))
				for _, r := range event.Remarks {
					fmt.Fprintf(stdout, "  %s  %s  %s\n", displaytext.SingleLine(r.ID), displaytext.SingleLine(r.Author), displaytext.SingleLine(r.Excerpt))
				}
			}
		}
		for _, pr := range page.Matches {
			fmt.Fprintf(stdout, "#%d  %s  %s\n", pr.Number, displaytext.SingleLine(pr.Title), pr.URL)
		}
		if page.Unavailable {
			fmt.Fprintln(stdout, "forge unavailable")
		}
	case "conversations":
		for _, thread := range result.Value.(fleetclient.ThreadReferences).Threads {
			fmt.Fprintf(stdout, "%s  %s  %s\n", thread.EnvironmentID, thread.ThreadID, displaytext.SingleLine(thread.Title))
		}
	case "list":
		list := result.Value.(fleetclient.Inventory)
		table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "machine\tsession\tterminal\tprovider/profile\tstate\tgroup\tdirectory")
		rows := make(map[group.Label][]fleetclient.Row)
		for _, peer := range list.Peers {
			for _, session := range peer.Sessions {
				rows[session.Group] = append(rows[session.Group], peer.Row(session))
			}
			if peer.OK {
				for _, r := range peer.Pending {
					profile := ""
					if r.Scope != nil {
						profile = r.Scope.Profile
					}
					fmt.Fprintf(table, "%s\t%s\t\t%s\t%s\t%s\t%s\n", peer.Label, displaytext.SingleLine(r.Name), profile, fleetclient.RecoveryLabel(r.State), displaytext.SingleLine(r.Group), displaytext.SingleLine(r.Workspace))
				}
			}
			if !peer.OK {
				fmt.Fprintf(table, "%s\t\t\t\tunavailable: %s\t\t\n", peer.Label, peer.Error.Code)
			} else if len(peer.Sessions) == 0 && len(peer.Pending) == 0 {
				fmt.Fprintf(table, "%s\tno matching sessions\t\t\t\t\t\n", peer.Label)
			}
		}
		for _, label := range slices.SortedFunc(maps.Keys(rows), group.Compare) {
			for _, entry := range rows[label] {
				row := entry.Session
				current := entry.Current()
				machine, provider := entry.Label, "terminal"
				if current.Kind == "remoteUnknown" {
					provider = "remote context unknown"
				} else {
					if current.Kind == "remote" {
						machine += " → " + current.Label
					}
					if current.Agent != nil {
						provider = current.Agent.Provider
						if current.Agent.Profile != "" {
							provider += "/" + current.Agent.Profile
						} else if provider == "Antigravity" {
							provider = "agy · account unverified"
						} else {
							provider += "/profile unknown"
						}
					}
				}
				target, _ := row.ManagedLiveTarget()
				if binding, managed := target.Binding.(api.ManagedBinding); managed && binding.Account.SubscriberUnverified() {
					provider += " · subscriber unverified"
				}
				// The cli keeps no notification store, so no row is ready.
				handle := row.TerminalHandle
				if len(row.LiveTargets) == 1 {
					handle, _ = api.EncodeLifecycleReference(row.LiveTargets[0])
				}
				state := fleetview.ProjectStatus(row, true, false, time.Now()).State
				if notice := row.RecoveryNotice(); notice != "" {
					state += " · " + notice
				}
				fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", machine, row.Name, handle, provider, state, fleetview.GroupHeading(label), current.CWD)
			}
		}
		if list.Partial {
			fmt.Fprintln(table, "partial inventory; unavailable hosts are listed above")
		} else if len(list.Peers) == 0 {
			fmt.Fprintln(table, "no machines in this view")
		}
		table.Flush()
		for _, peer := range list.Peers {
			if peer.OK && peer.Current != nil {
				c := peer.CurrentCounts()
				fmt.Fprintf(stdout, "%s · %d chats · %d shells · %d other terminals · %d outstanding\n", peer.Label, c.Chats, c.Shells, c.Terminals, c.Outstanding)
			}
			if text, _ := fleetview.RecoveryNotice(peer); text != "" {
				fmt.Fprintln(stdout, text)
			}
			if !peer.OK {
				continue
			}
			for _, profile := range peer.Profiles {
				for _, mode := range []api.LaunchMode{api.LaunchNative, api.LaunchManaged} {
					if reason := profile.Unavailable[mode]; !profile.Supports(mode) && reason != "" {
						fmt.Fprintf(stdout, "%s · %s · %s · %s\n", peer.Label, displaytext.SingleLine(profile.Label), mode, cmp.Or(api.ProfileUnavailableText(reason), "unavailable"))
					}
				}
			}
		}
	case "switch":
		value := result.Value.(api.AgentSwitchReceipt)
		fmt.Fprintln(stdout, value.Phase, value.Thread, value.Reason)
		if value.Target != nil {
			fmt.Fprintln(stdout, "pane", value.Target.PaneID)
		}
	case "start":
		value := result.Value.(fleetclient.StartResult)
		if value.LaunchID != "" {
			fmt.Fprintln(stdout, "launch id:", value.LaunchID)
		}
		if value.InputID != "" {
			fmt.Fprintln(stdout, "input id:", value.InputID)
		}
		if value.FirstInput != nil && value.FirstInput.Saved != nil {
			fmt.Fprintln(stdout, "saved conversation:", value.FirstInput.Saved.Conversation.Thread)
		}
		if value.Handle != "" {
			fmt.Fprintf(stdout, "target: %s on %s\n", value.Handle, value.Label)
		} else {
			fmt.Fprintln(stdout, "machine: "+value.Label)
		}
		if value.Terminal != nil {
			fmt.Fprintln(stdout, "session: "+value.Terminal.Session.Name)
		}
		if value.ReplyAddressIncluded != nil {
			fmt.Fprintf(stdout, "reply address included: %t\n", *value.ReplyAddressIncluded)
		}
		fmt.Fprintf(stdout, "creation: %s\nprompt: %s", value.Creation, value.Prompt)
		if value.Prompt == "written" {
			fmt.Fprint(stdout, "; provider acceptance unconfirmed")
		}
		fmt.Fprintln(stdout)
		if strings.HasPrefix(value.Handle, "s2.") {
			fmt.Fprintf(stdout, "enter with: skid enter --ref %s\n", value.Handle)
		}
		if !value.InspectionRef.IsZero() {
			fmt.Fprintf(stdout, "inspect terminal with: skid enter --ref %s\n", value.InspectionRef.Encode())
		}
		if failure := value.Failure; failure != nil {
			fmt.Fprintf(stderr, "start: %s (%s)\n", failure.Code, failure.Dispatch)
			switch failure.Code {
			case "readiness_timeout":
				fmt.Fprintln(stderr, "initial input readiness was not observed within the remaining launch budget")
			case "launch_refused", "native_first_input_refused":
				fmt.Fprintln(stderr, displaytext.SingleLine(cmp.Or(failure.Message, value.LaunchReason, "the host refused the request")))
			case "native_first_input_unresolved":
				if failure.Message != "" {
					fmt.Fprintln(stderr, displaytext.SingleLine(failure.Message))
				}
			case "launch_unresolved":
				if value.NativeArchiveRestored {
					fmt.Fprintln(stderr, failure.Message)
				}
			default:
				if message := fleetview.NamingErrorMessage(*failure); value.Creation == "not_sent" && message != "" {
					fmt.Fprintln(stderr, message)
				}
			}
		}
		if value.AdmissionFailure != nil {
			fmt.Fprintf(stderr, "parent registration: %s (%s)\n", value.AdmissionFailure.Code, value.AdmissionFailure.Dispatch)
		}
		if value.Failure != nil || value.AdmissionFailure != nil || value.Prompt == "unknown" {
			if value.Handle != "" {
				fmt.Fprintf(stderr, "inspect with: skid info %s --machine %s\n", value.Handle, machineArgument(value.Label))
			} else if value.Creation == "unknown" {
				if value.LaunchID != "" {
					fmt.Fprintf(stderr, "observe with: skid start --machine-id %s --id %s --observe\n", value.Machine, value.LaunchID)
				} else {
					fmt.Fprintf(stderr, "inspect with: skid list --machine %s; never relaunch uncertain creation\n", machineArgument(value.Label))
				}
			}
		}
		if value.Prompt == "unknown" {
			fmt.Fprintln(stderr, "never replay the uncertain prompt")
			if value.InputID != "" && value.LaunchID != "" {
				fmt.Fprintf(stderr, "observe with: skid start --machine-id %s --id %s --observe\n", value.Machine, value.LaunchID)
			}
		}
	case "info", "shell":
		if page, scoped := result.Value.(api.ReviewPage); scoped {
			if inspection := page.WorkInspection; inspection != nil {
				printWorkInspection(stdout, *inspection)
				break
			}
			for _, block := range page.Blocks {
				for _, line := range strings.Split(block.VisibleText, "\n") {
					fmt.Fprintln(stdout, displaytext.SingleLine(line))
				}
			}
			break
		}
		value := result.Value.(fleetclient.ObservedSession)
		fmt.Fprintf(stdout, "target: %s on %s\n", value.Session.TerminalHandle, value.Label)
		if operation != "info" {
			fmt.Fprintf(stdout, "created %s\nenter with: skid enter %s --machine %s\n", value.Session.Name, value.Session.TerminalHandle, machineArgument(value.Label))
		} else if value.Managed != nil && value.Managed.UsageLimits != nil {
			fmt.Fprintln(stdout, "usage limits")
			fmt.Fprintln(stdout, strings.Join(sessionui.ConversationUsageLines(*value.Managed.UsageLimits, time.Now()), "\n"))
		} else {
			row := value.Session
			current := row.Execution
			fmt.Fprintf(stdout, "session: %s\ngroup: %s\n", row.Name, fleetview.GroupHeading(row.Group))
			if row.ParentUnresolved {
				fmt.Fprintln(stdout, "parent: unresolved")
			}
			if current.Kind == "remote" {
				fmt.Fprintf(stdout, "running on: %s\n", current.Label)
			}
			if current.Kind == "remoteUnknown" {
				fmt.Fprintln(stdout, "remote context unknown")
			} else {
				cwd := current.CWD
				if cwd == "" {
					cwd = "directory unavailable"
				}
				fmt.Fprintf(stdout, "directory: %s\n", cwd)
				if current.Agent == nil {
					fmt.Fprintln(stdout, "agent: not detected")
				} else {
					profile := current.Agent.Profile
					if profile == "" {
						profile = "profile unknown"
						if current.Agent.Provider == "Antigravity" {
							profile = "account unverified"
						}
					}
					fmt.Fprintf(stdout, "provider: %s\nprofile: %s\n", current.Agent.Provider, profile)
				}
			}
			// info resolves a complete inventory, so its status is fresh; the cli
			// keeps no notification store, so it is never ready.
			view := fleetview.ProjectStatus(row, true, false, time.Now())
			fmt.Fprintln(stdout, "state: "+view.State)
			if value.Diagnostics == nil {
				fmt.Fprintln(stdout, "status reason: "+view.Reason)
			}
			if row.LaunchProfile != "" {
				fmt.Fprintf(stdout, "started with: %s\n", row.LaunchProfile)
			}
			fmt.Fprintf(stdout, "observed: %s\n", value.ObservedAt)
			if diagnostics := value.Diagnostics; diagnostics != nil {
				status, rules := row.TerminalStatus, "none"
				if len(diagnostics.Rules) > 0 {
					rules = strings.Join(diagnostics.Rules, ", ")
				}
				fmt.Fprintf(stdout, "status evidence\n  activity: %s\n  source: %s\n  interaction: %s\n  reason: %s\n  rules: %s\n", status.Activity, status.Source, status.Interaction, view.Reason, rules)
			}
		}
	case "group":
		fmt.Fprintln(stdout, "target: "+targetText(command.request, command.machines))
		text := "group assigned\n"
		if command.request.Group.IsUnassigned() {
			text = "group cleared\n"
		}
		io.WriteString(stdout, text)
	case "project-action":
		view := result.Value.(api.ProjectActions)
		fmt.Fprintln(stdout, "project", displaytext.SingleLine(view.Project))
		fmt.Fprintln(stdout, "working directory", displaytext.SingleLine(view.CWD))
		for _, a := range view.Actions {
			fmt.Fprintln(stdout, "active", displaytext.SingleLine(a.Name))
		}
		for _, a := range view.Available {
			fmt.Fprintln(stdout, "available to import", displaytext.SingleLine(a.Name))
		}
		if view.Problem != "" {
			fmt.Fprintln(stdout, displaytext.SingleLine(view.Problem))
		}
		if view.Run != nil {
			fmt.Fprintln(stdout, displaytext.SingleLine(view.Run.Name), view.Run.State, view.Run.ID)
		}
	case "wait":
		value := result.Value.(fleetclient.WaitResult)
		request := fleetclient.Request{Ref: value.Target.Reference}
		fmt.Fprintf(stdout, "target: %s\nwait: %s", targetText(request, command.machines), value.Outcome)
		switch value.Outcome {
		case "matched":
			fmt.Fprintf(stdout, "; observed %s; task completion unconfirmed.\n", command.request.State)
		case "timeout":
			fmt.Fprintln(stdout, "; observation ended; no stop was sent.")
		case "target_changed":
			fmt.Fprintln(stdout, "; target changed; observation ended.")
		default:
			fmt.Fprintln(stdout)
		}
		if status := value.TerminalStatus; status != nil {
			fmt.Fprintf(stdout, "activity: %s; interaction: %s; source: %s\n", status.Activity, status.Interaction, status.Source)
		}
	default:
		value := result.Value.(api.WriteResult)
		fmt.Fprintln(stdout, "target: "+targetText(command.request, command.machines))
		fmt.Fprintf(stdout, "%s %s: %s; %s\n", value.Method, operation, value.Outcome, fleetview.WriteText(operation, value))
	}

	if _, err := output.Write(human.Bytes()); err != nil {
		return 1
	}
	return result.ExitCode(operation)
}

func targetText(request fleetclient.Request, machines []fleetclient.Machine) string {
	handle, label := request.Handle, request.Machine
	if !request.Ref.IsZero() {
		handle, label = request.Ref.Handle(), ""
		for _, machine := range machines {
			if machine.Handle == request.Ref.Machine {
				label = machine.Label
				break
			}
		}
	}
	for _, machine := range machines {
		if strings.EqualFold(machine.Label, label) {
			label = machine.Label
			break
		}
	}
	if label != "" {
		if handle == "" {
			return "on " + label
		}
		return handle + " on " + label
	}
	return handle
}

func machineArgument(label string) string {
	return "'" + strings.ReplaceAll(label, "'", "'\\''") + "'"
}

func reportFailure(writer io.Writer, failure fleetclient.Failure, request fleetclient.Request, machines []fleetclient.Machine) {
	if !failure.Target.IsZero() {
		request.Ref, request.Handle, request.Machine = failure.Target.Reference, "", ""
	}
	target := strings.TrimSpace(request.Operation + " " + targetText(request, machines))
	fmt.Fprintf(writer, "%s: %s (%s)\n", target, failure.Code, failure.Dispatch)
	if request.Operation == "feedback" {
		if failure.Message != "" {
			fmt.Fprintln(writer, displaytext.SingleLine(failure.Message))
		}
		return
	}
	message := fleetview.ErrorMessage(failure, request)
	if message != failure.Code+" ("+failure.Dispatch+")" {
		fmt.Fprintln(writer, message)
	}
	switch failure.Code {
	case "ObserveGoalControl":
		fmt.Fprintln(writer, "omit --want-result for /goal, then observe its control receipt with the original id")
	case "UseSessionUsageLimits":
		fmt.Fprintln(writer, "use skid info HANDLE --usage-limits to read this account’s allowance")
	case "FeedbackConsentRequired":
		fmt.Fprintln(writer, "open the session’s feedback control to review what will be shared")
	case "handle_ambiguous":
		fmt.Fprintln(writer, "use --machine HOST to choose the host")
	case "inventory_incomplete":
		fmt.Fprintln(writer, "a peer is unavailable; use --machine HOST to limit discovery")
	case "configuration_invalid":
		fmt.Fprintln(writer, "run skid install; use --config PATH only to select another private state directory")
	}
	if failure.Dispatch == "unknown" {
		fmt.Fprintln(writer, "inspect before any further write; never replay an uncertain write")
	}
}
