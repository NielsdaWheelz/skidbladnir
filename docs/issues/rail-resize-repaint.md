# old rows survive a desktop rail resize

a native visit can retain old text in the left session rail after the window
regains height. the view heading disappears and old session names can overlap
new group labels. this makes the rail hard to read after resizing.

on macbook with tmux 3.8, open a native visit beside an expanded rail with
enough rows to fill a ten-row window. resize from 162 × 32 to 162 × 10,
then 161 × 10, then 162 × 32. return the keys to the rail and refresh. in
the captured baseline frame, the first row read `$      overflow child e`
where the view selector belonged. the session-family candidate reproduced
the same defect. the native terminal and the right sidebar stayed readable.

the session-family verification bundle contains the baseline frame
`native-pty-resize-frames/baseline-geometry.txt` and
`native-pty-resize-baseline.log`. resolve when the first stable frame after
this resize sequence matches a freshly opened rail at the same size,
including the view selector, group captions and selectable session rows.
