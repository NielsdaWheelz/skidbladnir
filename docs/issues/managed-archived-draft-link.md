# prompt links to archived threads

a link to a known archived thread can name a draft even after its live pane has gone. stable t3 v0.1.13 fills the local draft once the archived thread detail loads. skid’s android link currently requires the enrolled host to identify a pane and that exact pane to expose the thread’s shared editor. a thread without a live pane cannot accept the link.

the archived editor is parked with the app thread. the live editor route cannot prove its current contents or revision. see `managed/src/skid_managed/_app_lifecycle.py` and the archived detail test in `apps/mobile/src/features/prompt-links/threadPromptLink.test.ts` at the stable pin.

close when an enrolled client can open the exact archived thread, choose keep or replace against its parked text, and see the result after an ordinary restore. preserve attached items, reject a changed draft and observe zero provider sends or launches from opening the link.
