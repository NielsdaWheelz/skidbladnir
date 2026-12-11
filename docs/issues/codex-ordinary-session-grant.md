# stock codex omits per-command session grants

§7 and §11 require `acceptForSession` for ordinary command approvals. stock codex 0.174.0 omits that choice from ordinary command callbacks. it still decodes the enum and offers it for network approvals. skid exposes and translates the choice when offered. adding it to ordinary callbacks would invent an option the provider withholds.

on macbook, the enrolled codex-work profile with isolated rules requested escalation for a scratch-only command. the callback exposed allow once, an execpolicy amendment, and stop. see `p3-codex-work-live/check.log` (`faf48e978b454400ef37073c67dd4e2dc9f9d93e85a019cd01b371614cae33dd`) and the pinned native source, `codex-rs/protocol/src/approvals.rs::ExecApprovalRequestEvent::default_available_decisions`. command allow once, amendment persistence and removal, and a separate file session grant did pass.

resolve when the supported provider offers the ordinary session option and a repeated scratch command demonstrates its native effect, or amend the spec to require it only when offered.
