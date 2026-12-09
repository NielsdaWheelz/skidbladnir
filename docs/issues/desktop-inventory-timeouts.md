# desktop inventory times out as managed writers accumulate

on december 9, 2026, the installed desktop browser and gateway both ran `v0.40.2` (`75380f80`). an inventory failure marked desktop unavailable even while its gateway was serving other requests. the checkout sidebar also lost the selected repository's status.

## incident evidence

desktop gateway journal, 00:55:00–01:01:55 pst, before diagnostic probes:

| route | result | requests | median server time |
| --- | --- | ---: | ---: |
| session inventory | 200 | 60 | 4,798 ms |
| session inventory | 500 | 88 | 4,924 ms |
| checkout | 422, checkout unavailable | 9 | 3,002 ms |
| checkout | 409, terminal unavailable | 6 | 1,590 ms |
| host quota evidence | 200 | 21 | 0 ms |

a read-only request to the checkout endpoint on loopback returned 422 and “the read took too long.” in 3.01 s. the corresponding git status command completed in 11 ms. the journal does not establish the cause of the separate 409 responses.

## cause

in the installed release, `sessions.Manager.List` walks saved writers in sequence. each eligible writer calls `ResolveManaged`, which starts a new python `--reference-catalog` process to resolve the conversation before it checks the worker socket. each helper imports the catalog and parses the host's identity files again. 20 records qualified, including four whose recorded process and socket were both absent. the host held 20 identity files.

one serial pass using the installed helper and read-only current queries for those 20 records took 5.736 s. in one interpreter the catalog import took 194 ms and all 20 queries then took 37 ms combined. these timings isolate the catalog portion. full inventory also reads terminal and worker state. the full gateway request has a five-second deadline. the browser polls every five seconds and marks the host unavailable on a failed inventory. the hub observer also polls the host independently.

checkout spends its three-second budget on target resolution, git and a full host list to discover other sessions sharing the checkout and recheck the selected row. the shared-session lookup makes the selected repository depend on every managed writer. the pre-incident count of still-existing eligible records grew from eight by 20:59 to twenty by 00:59. median successful inventory time rose from 1.71 s in the first of those hours to 4.22 s in the last.

## repair and verification

at `6fe53028`, main serves the browser's current rows through `/v2/current`. checkout still calls `gateway.sessions.List`. verify the current-row path on a populated desktop and have checkout obtain session locations without rebuilding every managed writer. preserve exact target checks for actions and report a failed inventory as a failed read.

reproduce on the installed release with `skid list --machine desktop --json` and the checkout sidebar on a local git session. compare against `journalctl --user -u skidbladnir.service`. verify both surfaces under normal concurrent browser and hub polling with at least the incident's mix of 20 records, including exited writers. the host must stay listed, the selected checkout and its sharers must remain correct, and neither read should start one catalog interpreter per writer.
