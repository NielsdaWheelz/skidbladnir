# long worktree continuation prompts

stable v0.1.13 accepts a trimmed continuation prompt up to 120,000 javascript string units. skid’s review input accepts 32,768 utf-8 bytes. the native worktree tool checks the delivery limit before it records the move. a valid stable prompt can therefore be refused while the source writer and checkout stay in place. 32,769 ascii letters reproduce the difference. [stable contract](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/packages/contracts/src/worktreeMcp.ts#L24-L29) · [delivery limit](../../internal/api/review.go)

close when a detached signed-provider journey moves the same thread and delivers one complete continuation at the stable limit, including multibyte text, with an over-limit request refused before the move.
