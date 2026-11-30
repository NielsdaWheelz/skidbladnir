//go:build darwin && cgo

package pressure

/*
#include <mach/mach.h>
#include <math.h>
#include <stdlib.h>
#include <sys/mount.h>
#include <sys/sysctl.h>

struct skid_pressure_sample {
  uint64_t cpu_total;
  uint64_t cpu_idle;
  double load;
  int logical_cpus;
  int memory_pressure;
  double swap_total;
  double swap_used;
  uint64_t disk_blocks;
  uint64_t disk_available;
  unsigned int valid;
};

static struct skid_pressure_sample skid_collect_pressure(void) {
  struct skid_pressure_sample out = {0};
  host_cpu_load_info_data_t cpu; mach_msg_type_number_t count = HOST_CPU_LOAD_INFO_COUNT;
  mach_port_t host = mach_host_self();
  kern_return_t cpu_result = KERN_FAILURE;
  if (MACH_PORT_VALID(host)) {
    cpu_result = host_statistics(host, HOST_CPU_LOAD_INFO, (host_info_t)&cpu, &count);
    mach_port_deallocate(mach_task_self(), host);
  }
  if (cpu_result == KERN_SUCCESS) {
    out.cpu_idle = cpu.cpu_ticks[CPU_STATE_IDLE];
    for (int i = 0; i < CPU_STATE_MAX; i++) out.cpu_total += cpu.cpu_ticks[i];
    out.valid |= 1;
  }
  if (getloadavg(&out.load, 1) == 1 && out.load >= 0) out.valid |= 2;
  size_t size = sizeof(out.logical_cpus);
  if (sysctlbyname("hw.logicalcpu", &out.logical_cpus, &size, NULL, 0) == 0 && out.logical_cpus > 0) out.valid |= 4;
  size = sizeof(out.memory_pressure);
  if (sysctlbyname("kern.memorystatus_vm_pressure_level", &out.memory_pressure, &size, NULL, 0) == 0) out.valid |= 8;
  struct xsw_usage swap; size = sizeof(swap);
  if (sysctlbyname("vm.swapusage", &swap, &size, NULL, 0) == 0) { out.swap_total = swap.xsu_total; out.swap_used = swap.xsu_used; out.valid |= 16; }
  struct statfs disk;
  if (statfs("/", &disk) == 0 && disk.f_blocks > 0) { out.disk_blocks = disk.f_blocks; out.disk_available = disk.f_bavail; out.valid |= 32; }
  return out;
}
*/
import "C"

var unsupported = []string{"cpuPsiSomeAvg60Percent", "ioPsiFullAvg60Percent", "memoryAvailablePercent", "memoryPsiFullAvg60Percent"}

func (collector *collector) collect() Signals {
	raw := C.skid_collect_pressure()
	signals := Signals{}
	if raw.valid&1 != 0 {
		signals.CPU = collector.observeCPU(cpuCounters{total: uint64(raw.cpu_total), idle: uint64(raw.cpu_idle)})
	}
	if raw.valid&6 == 6 {
		signals.Load = loadSignal(float64(raw.load) / float64(raw.logical_cpus))
	}
	if raw.valid&8 != 0 {
		// the kernel's own verdict; any other level leaves memory pressure unobserved
		switch int(raw.memory_pressure) {
		case 1:
			signals.MemoryPressure = signal[string, severity]{Value: "Normal", State: normal}
		case 2:
			signals.MemoryPressure = signal[string, severity]{Value: "Warning", State: warm}
		case 4:
			signals.MemoryPressure = signal[string, severity]{Value: "Critical", State: hot}
		}
	}
	if raw.valid&16 != 0 {
		if raw.swap_total == 0 {
			signals.SwapUsed = infoSignal{0, informational}
		} else if raw.swap_used <= raw.swap_total {
			signals.SwapUsed = infoSignal{float64(raw.swap_used) * 100 / float64(raw.swap_total), informational}
		}
	}
	if raw.valid&32 != 0 && raw.disk_available <= raw.disk_blocks {
		signals.DiskAvailable = diskSignal(float64(raw.disk_available) * 100 / float64(raw.disk_blocks))
	}
	return signals
}
