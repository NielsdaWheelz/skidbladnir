# desktop parent editor

an opening captures the child lifetime, expected relationship and accepted
parent. typing and arrows change the query or highlight. enter or tab accepts
the choice and refreshes a stale expected relationship for review. ctrl-s can
save the accepted value directly from the chooser when the query is empty.
the same guard supplies the refusal and admits submission. it checks the
original child and the visible review, including after inventory changes.

## phases and owners

| visible phase | deciding fact | transition |
| --- | --- | --- |
| choose | ordinary focus on the picker | enter or tab → review |
| review | accepted choice has focus | tab or shift-tab → choose |
| reconcile | exact edit has an unknown outcome | enter or ctrl-s → retry that edit |
| committed | a grant still needs settlement for this exact acknowledged edit | ctrl-e → settlement review |
| settlement review | ctrl-e opened a known grant | escape → underlying phase, enter → settle the displayed grant |

`parent.go` owns the focus and the receipt transitions. settlement review
overlays any underlying phase with a grant. reconcile and committed are
exclusive. an uncertain edit can coexist with a different predecessor's
grant. a confirmed abort can leave its own grant to settle while the chooser
is editable. a clear can commit while an older grant is still known. grant
presence alone says nothing about whether the current edit committed.

## submission and loss

- the browser owns one in-flight request. a guard refusal submits nothing.
  a first `not_sent` reply leaves no unresolved edit, even if it supplies a
  predecessor grant. an unknown reply retains the exact request. a later
  refusal preserves that uncertainty unless a durable abort releases it.
- a durable abort returns to the chooser. a committed reply clears retry and
  either leaves the exact grant to settle or closes the live fold. a clear
  parks a known predecessor grant on close. reopening that lifetime starts
  from the current row's relationship and offers the same grant for settlement.
  settlement failure returns to the underlying phase with the grant retained.
  successful settlement clears the grant, closes a live committed fold, and
  otherwise preserves its chooser, review or retry. former-parent cleanup has
  its own verdict. readers still determine grouping and disclosure from inventory.
- loss snapshots the text, accepted value and highlight in a local draft.
  that draft can accept text and park while the original request retains its
  value and lifetime. a late reply updates the original verdict and cannot
  close the lost fold, details or the successor. parking keeps retry or grant
  facts per exact lifetime. a lost fold can park an unsubmitted settlement
  review, which the same lifetime can reopen. a retry can update the receipt
  for that exact edit. a fresh edit has its own receipt owner.
