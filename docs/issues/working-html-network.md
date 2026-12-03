# outside resources in a working html preview

a saved html page can render and run its own code. the viewer reads eligible relative files below the selected page’s folder. it checks the original page revision and keeps each resource’s first verified bytes until the view closes. reopen the file to pick up edits.

the pinned viewer permits a document to fetch outside assets or submit a form, subject to the receiving browser’s rules. skid currently limits automatic requests and form submissions to the preview’s origin. a page that needs a public stylesheet, script or remote form can therefore behave differently. the receiving client enforces that restriction. [pinned response policy](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/apps/server/src/http.ts#L75-L81) · [pinned document frame](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/apps/web/src/components/files/BrowserDocumentFrame.tsx#L266-L285)

the standalone desktop browser opened a local popup and saved the bytes of a user-requested download. its default same-frame outside link hit the frame policy. mac and android use their own native outside-link handling.

reproduce with two ordinary web origins. open a working html file with a relative stylesheet, an outside stylesheet, and a form aimed at the second origin. the relative style appears. the second server records zero requests. closing this issue requires an explicit decision on that network access, or ordinary client proof that the supported destinations work while host credentials and unrelated workspace files stay private.
