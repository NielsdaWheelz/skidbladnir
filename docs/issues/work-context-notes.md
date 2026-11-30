# retain human intent without inferring it from terminal output

status: exploratory product proposal from the
[workspace review](workspace-coherence.md).

problem: terminal inventory preserves process/session facts but does not tell the
returning owner what they intended to do next. agent silence or an idle screen
cannot reconstruct that intention reliably.

impact: returning after an interruption or a day away requires re-reading terminals
and remembering the next decision. this is different from missing provider history.

evidence: current groups are tmux labels and views are derived from observed
inventory (`internal/group`, phone `Groups.kt`); no persistent work-context note
owner exists in the reviewed product. proposed [launch presets](project-launch-presets.md)
may supply a suitable identity, but are themselves unapproved.
