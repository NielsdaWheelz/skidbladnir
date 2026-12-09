# returning through a history cursor skips messages

on `v0.40.2` and `d32dd685`, the production worker pager returned numbered messages 17–24 at the head and 9–16 on the preceding page. after appending 25–27, reading the advertised newer cursor returned 20–27. a reader walking forward missed 17–19. the fixture used in-memory native rows and stable older cursors.

a reverse link issued from a bare head remembers how to reopen the provider's latest page. it needs the particular head or verified source boundary used to issue the link. [worker pager](../../managed/src/skid_managed/_review_view.py) · [design and acceptance](../managed-reader-scrolling.md)

close when both traversal directions preserve all source identities and bytes through an append, including a multi-chunk window and an item split between pages. evict or change the recorded boundary and require explicit expiry. a separate user action may always jump to the current live head.
