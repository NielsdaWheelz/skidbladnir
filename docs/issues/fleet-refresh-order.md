# overlapping fleet file reads can restore an older roster

the desktop starts its inventory refresh and notification read together. both call `fleetclient.Client.Refresh` on the same client. a read can finish decoding the old file, pause, then publish it after another read has adopted the replacement. lookups can use removed machines or former origins until the next refresh. each individual snapshot is internally coherent.

a fixture paused one reader between `fleet.ReadLocal` and `Client.Adopt`, atomically replaced the file, completed a second refresh, then released the first. the removed peer returned to the client while the replacement remained on disk. the same interleaving reverted revision 9 to 8 within one fleet and replaced revision 1 of a new fleet with revision 8 of its predecessor. revision numbers are local to a fleet.

resolve when overlapping file reads cannot publish the earlier file last, a legitimate fleet change can restart its revision sequence, a failed read preserves the last admitted routes, and foreground lookups can proceed while a new file is read. the service already has a single in-process watch publishing its routes.
