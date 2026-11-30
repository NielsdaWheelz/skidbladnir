# duplicate notification records

older hubs could accept two inventory rows for one session lifetime and write two records for its notification slot. on a private rehearsal, a scripted peer supplied identical rows and the shipping observer served both. the handled endpoint accepted the exact slot and episode 2, but only the first record stored that acknowledgement. both records still named episode 2. its public state kept saying post for that same episode after a valid poll and a restart.

a valid poll can also return one public row while leaving both physical records on disk. the observer indexes prior records by slot, keeps the last, and compares the count of unique slots with the new inventory before deciding whether to write. a genuinely changed observation eventually rewrites the file. the shipping gateway rejects duplicate session ids at its tmux ingress. these outcomes were reproduced with private synthetic data.

resolution requires one durable record per active slot after a valid observation, including after restart. an exact acknowledgement must survive when both old records identify the same target, foreground, cause and episode. distinct historical episodes can describe different work. verify those separately, preserve other machines' records during any repair, and check the installed hub's physical records before choosing a repair.
