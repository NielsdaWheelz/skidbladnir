# carry an unacknowledged stock result across an upgrade

an ordinary upgrade from v0.37 still pauses when the worker results directory contains a job’s original `.result` or a receipt whose `acked` field is false. the original release can serve and acknowledge those bytes. a parked job cannot yet finish its wait/result/ack sequence against the replacement gateway.

`internal/install/predecessor.go` checks the old job id, digest, terminal state and acknowledgement. the replacement reader in `internal/review/results.go` additionally checks the action id, thread, epoch, actual root, accepted item and answer hash against its receipt. a conversion needs the original caller and input binding as well as the sealed bytes. reconstructing those fields from a live pane or a current conversation would attribute the result to a new execution.

close this after a stock gateway and matched jarvis retain an unacknowledged result through a real upgrade, including interruption and retry during conversion. the original caller must read identical bytes using the original action id and acknowledge once. a different caller or digest must fail. preserve the original files wherever the mapping cannot be proved.
