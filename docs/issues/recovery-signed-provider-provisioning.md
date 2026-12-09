# qualify and provision the native codex binary for each signed release

the release packer, checker and installer now require a canonical digest for the qualified native receiver. release sources must supply a reviewed digest as `deployment/providers/codex-receiver-darwin-arm64.sha256` and `deployment/providers/codex-receiver-linux-amd64.sha256`. the signed archive carries the selected platform’s value beside the launcher. the offline upgrade census uses that verified candidate pin before publishing.

the two production files remain absent. the companion dev-server branch records the audited source patch and normalized lock, and a private macbook build proved the receiver contract. the matching supported linux binary, signed production packaging and dev-server provisioning of the exact executable are unqualified. a signed hash authenticates the requirement, not the existing executable.

a bare receiver executable is not the provider distribution. the pinned upstream package also provides the exec server, code-mode host and bundled tools. on linux the release executable pins the bundled bubblewrap digest at build time. qualify the rebuilt entrypoint with the exact-version upstream resources. stage the package in an immutable generation. the signed skid release must admit the selected digest before activation. do not overwrite a live executable or independently advance two current pointers.

resolve when a signed release and the supported provider installation select the same qualified executable on each platform. exercise an enrolled wrapper, reject the wrong executable or digest, and verify two exact reopens after isolated runtime loss. the owner waived physical reboot checks. no qualification activates a provider on personal accounts.
