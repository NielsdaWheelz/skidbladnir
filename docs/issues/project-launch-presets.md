# repeated launches require reconstructing work locations

status: product/configuration proposal from the
[workspace review](workspace-coherence.md); requires explicit scope acceptance.

problem: the phone's forge opens with no machine or profile. the owner repeatedly
selects machine, launch command and directory for familiar work. the current
configuration has profiles and a desktop default machine, not a persistent project
or launch preset concept.

impact: starting work requires remembering infrastructure. a project spanning
computers has no explicit mapping between its identity and host-local checkouts.

evidence: `SkidbladnirController.kt:400-406` (`openForge`),
`ForgeSheet.kt:118-161` (machine/profile selection), `internal/hostconfig/config.go`,
and configuration. machine changes currently
clear dependent launch/directory choices. existing groups are observed labels in
tmux, not durable project records.
