//go:build darwin && cgo

package listeners

/*
#include <arpa/inet.h>
#include <errno.h>
#include <libproc.h>
#include <mach/mach.h>
#include <signal.h>
#include <stdlib.h>

// One read owns the complete descriptor table or fails. A truncated list must
// never turn a multi-listener process into a stoppable single-listener row.
static int listeners_fds(int pid, struct proc_fdinfo **out) {
	int n = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, NULL, 0);
	if (n <= 0 || n > 16*1024*1024) return -1;
	n += 64 * sizeof(struct proc_fdinfo);
	*out = malloc(n);
	if (!*out) return -1;
	int got = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, *out, n);
	return got > 0 && got < n && got % sizeof(struct proc_fdinfo) == 0 ? got/sizeof(struct proc_fdinfo) : -1;
}

static int listeners_socket(int pid, struct proc_fdinfo fd, char *address, int *port, uint64_t *generation) {
	if (fd.proc_fdtype != PROX_FDTYPE_SOCKET) return 0;
	struct socket_fdinfo s;
	if (proc_pidfdinfo(pid, fd.proc_fd, PROC_PIDFDSOCKETINFO, &s, sizeof(s)) != sizeof(s)) return -1;
	if (s.psi.soi_kind != SOCKINFO_TCP || s.psi.soi_proto.pri_tcp.tcpsi_state != TSI_S_LISTEN) return 0;
	struct in_sockinfo *i = &s.psi.soi_proto.pri_tcp.tcpsi_ini;
	int family = s.psi.soi_family;
	void *addr = family == AF_INET ? (void *)&i->insi_laddr.ina_46.i46a_addr4 : (void *)&i->insi_laddr.ina_6;
	if (!inet_ntop(family, addr, address, INET6_ADDRSTRLEN)) return -1;
	*port = ntohs(i->insi_lport);
	*generation = i->insi_gencnt;
	return *generation && *port ? 1 : -1;
}

static int listeners_token(int pid, audit_token_t *token) {
	mach_port_t task;
	if (task_name_for_pid(mach_task_self(), pid, &task) != KERN_SUCCESS) return -1;
	mach_msg_type_number_t count = TASK_AUDIT_TOKEN_COUNT;
	kern_return_t result = task_info(task, TASK_AUDIT_TOKEN, (task_info_t)token, &count);
	mach_port_deallocate(mach_task_self(), task);
	return result == KERN_SUCCESS && count == TASK_AUDIT_TOKEN_COUNT ? 0 : -1;
}
*/
import "C"

import (
	"errors"
	"strconv"
	"unsafe"
)

func processSockets(pid int) ([]socket, error) {
	var fds *C.struct_proc_fdinfo
	n := C.listeners_fds(C.int(pid), &fds)
	defer C.free(unsafe.Pointer(fds))
	if n < 0 {
		return nil, errors.New("descriptor table unavailable")
	}
	var result []socket
	seen := map[uint64]bool{}
	for _, fd := range unsafe.Slice(fds, int(n)) {
		var address [C.INET6_ADDRSTRLEN]C.char
		var port C.int
		var generation C.uint64_t
		switch C.listeners_socket(C.int(pid), fd, &address[0], &port, &generation) {
		case -1:
			return nil, errors.New("socket changed")
		case 1:
			key := uint64(generation)
			if !seen[key] {
				result = append(result, socket{C.GoString(&address[0]), int(port), strconv.FormatUint(key, 10)})
				seen[key] = true
			}
		}
	}
	return result, nil
}

func terminate(pid int, verify func() bool) string {
	var token C.audit_token_t
	if C.listeners_token(C.int(pid), &token) != 0 {
		return "cannot verify process identity"
	}
	if !verify() {
		return "listener changed · refresh and select again"
	}
	if C.proc_signal_with_audittoken(&token, C.SIGTERM) != 0 {
		return "could not signal the selected process"
	}
	return "stop requested"
}
