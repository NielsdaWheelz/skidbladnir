# live follow can display an old transcript page

two reader-level reproductions on `d32dd685` ended with follow on and an old page on screen. both used synthetic pages and the production scroll, page acceptance and paint paths. [page acceptance and follow](../../internal/sessionui/passage_region.go)

- scroll up, then let the latest page drop the first numbered row and append row 100. return to the bottom. the reader retained the old page when it could no longer map the reading position. resuming follow flipped the flag and left row 99 at the bottom, even after a successful unchanged poll.
- request older history, reverse direction and return to the live tail while the request is pending. deliver the older reply. the reader accepts it and replaces the live window while follow stays on.

close when returning to live immediately paints the newest available page, an unchanged poll keeps it there, and an older request that the reader has since left cannot reposition the viewport. while reading history, new output must preserve the reader's place.
