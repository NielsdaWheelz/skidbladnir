# local status can exceed the fleet client’s response budget

a private 14,200-computer roster encoded to 4,138,625 bytes in the hub’s
computer view. its local status response encoded to 4,206,567 bytes. the
gateway returned 200. both forms of `skid status` read through the fleet
client’s 4 mib ceiling and reported the service unavailable. a 14,000-row
control produced a readable 4,147,167-byte status response. these counts
describe the fixture. record sizes depend on names and reports.

resolved when local status can display the enrolled computers and their
reports for this case while remote fleet calls keep their response budget.
cover human and json output, member order, and last reports.
