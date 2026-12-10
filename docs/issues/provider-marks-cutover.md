# provider marks fleet cutover

the [provider identity plan](../provider-identity.md) ships the hub, desktop and android changes together. older clients need provider-bearing labels to name the provider. the released gateway also renders agy's label as `personal`, so an early dev-server pin breaks old clients even before the yaml changes.

install the release on every desktop, reopen its running browsers and install the signed apk. then update the dev-server pin and its yaml labels. apply the new settings and confirm that clients read the new labels, and that a refused config leaves the accepted settings in place.

on rollback restore provider-bearing labels before opening old clients. desktop passages journals keep the recipient's `label` field for the old reader. the new reader uses current inventory to display the identity.

resolved when the acceptance checks are recorded, all fleet clients are on the coordinated release and inventory shows the final labels. remove this issue and the implementation plan after the cutover.
