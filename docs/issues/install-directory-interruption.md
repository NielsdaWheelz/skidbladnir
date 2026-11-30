# interruption during portable directory replacement

the installer keeps support for absolute xdg data directories on filesystems without native directory exchange. on a volume that supports exchange, same-version gateway repair and mac terminal runtime replacement switch the public name in one operation. the staged runtime is separate from the incoming gateway.

on a filesystem that explicitly lacks exchange, the installer moves the old directory into staging and then publishes its replacement. killing it between those operations leaves the public path absent and the old tree in staging. a failed restoration retains staging and reports the displaced path. the gateway has already stopped, along with the terminal service when its runtime changes. configuration and workspace state live elsewhere.

linux minix v3 returned an unsupported exchange flag error and successfully performed the ordinary renames in a private guest. the linux nfs and native ext2 drivers also reject exchange. nfs can report a failed ordinary rename after the server completed it. on a displacement error the installer keeps staging if the previously unused displacement path exists or cannot be inspected. other ambiguous remote outcomes and power-loss durability remain unverified. [linux nfs](https://github.com/torvalds/linux/blob/v6.8/fs/nfs/dir.c#L2495-L2496), [linux ext2](https://github.com/torvalds/linux/blob/v6.8/fs/ext2/namei.c#L313-L314), [rename failure on nfs](https://man7.org/linux/man-pages/man2/rename.2.html#BUGS).

close when interruption leaves a previously installed gateway and mac terminal runtime reachable throughout repair on the remaining supported filesystems. reproduce with a populated destination and interrupt immediately after ordinary displacement.
