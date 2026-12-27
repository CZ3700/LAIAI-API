//go:build darwin && cgo

package adapterhost

/*
#include <libproc.h>
#include <sys/resource.h>

static uint64_t resident_bytes(int pid) {
 struct rusage_info_v0 r;
 if (proc_pid_rusage(pid, RUSAGE_INFO_V0, (rusage_info_t *)&r) != 0) return 0;
 return r.ri_resident_size;
}
*/
import "C"
import "github.com/laiai/laiai-next/core/internal/adapterhost/wire"

func withinMemoryLimit(pid int) bool {
	bytes := uint64(C.resident_bytes(C.int(pid)))
	return bytes > 0 && bytes <= wire.ResidentLimit
}
