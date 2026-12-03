# rich working-file previews

the current working-file view shows utf-8 text up to one mib. a binary file
shows a short notice and can open in the configured host editor. t3 0.1.13
also renders images, audio, notebooks, office documents, tables, and fonts in
the app. the reference routes are in
`apps/web/src/components/files/FilePreviewPanel.tsx` and
`apps/web/src/components/files/AttachmentFilePreview.tsx` at
`bc0f04da94f64b5e487c598761a43b4cf06b2ac9`.

open a changed image from a checkout or a completed agent edit to reproduce.
close when each supported format has an appropriate preview on both clients,
with the same verified host, file, and read limits.
