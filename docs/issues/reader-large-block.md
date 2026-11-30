# one terminal cell can exceed the desktop reader's feedback budget

a permitted 16 mib aside answer can contain one grapheme spanning almost every
byte. moving the caret off that cell changes its styling. the bubble tea renderer
sends the cell to the terminal again. the byte count of a frame is independent
of its column count.

on macbook, open a 16,777,216-byte answer consisting of an ascii letter, repeated
combining acute accents and a short end marker in the 120 by 38 reader. send
right arrow through a private pty and time the changed marker in its output.
the first frame through its footer took 3.48 s. the marker took 1.96 s after
the key, with another 16.78 mb written. this measures the native renderer and
pty, excluding physical terminal painting. the reader alone constructed a
comparable unchanged-size frame in 71 ms cold and 19 ms after the key.

resolved when the terminal visibly acknowledges this navigation within 400 ms
on the supported desktop path and preserves every displayed and selected
source byte. separate initial delivery, interactive repaint and physical
terminal latency in the result.
