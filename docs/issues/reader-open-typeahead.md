# typing q can quit skid while a conversation opens

from the session list, press enter on a managed conversation that has never
been opened in this browser. while its first page is loading, type the q in
“quick question”. skid cancels the open and quits. the hosted session
survives, but the browser loses its in-memory tabs.

at `c89d4aca`, a temporary test sent q through the browser update with a
first page pending from the list. it observed both the cancelled open and
the quit command. the eight tab rehearsal cases covered a failed first
page and a cached reader. they did not type into this wait.

resolved when ordinary typing during that wait cannot trigger a list
command and the browser still offers a deliberate way to cancel or
choose another tab.
