# interruption can hide installed executables

reinstalling the active release moves its directory into staging before moving the verified replacement into place. mac terminal runtime replacement uses the same sequence. killing the installer between those renames leaves the public path absent. the gateway has already stopped. the mac terminal service has also stopped when its runtime changes. the old executable tree remains in staging. configuration and workspace state live elsewhere.

a private process killed immediately after the first rename reproduced both missing paths on apfs and the gateway case on linux ext4. an upgrade to a fresh release directory leaves the prior current release accessible until the link switches.

the installer accepts an absolute xdg data directory. native exchange works on apfs and ext4. the linux nfs and native ext2 drivers reject the exchange flag. the stable current link selects the gateway. the mac terminal service opens a separate fixed directory. [linux nfs](https://github.com/torvalds/linux/blob/v6.8/fs/nfs/dir.c#L2495-L2496), [linux ext2](https://github.com/torvalds/linux/blob/v6.8/fs/ext2/namei.c#L313-L314).

close when a process interruption at either rename boundary leaves an existing installation reachable throughout same-version repair and mac runtime replacement across the supported filesystem contract. verify the abrupt exit and a subsequent repair using private fixtures.
