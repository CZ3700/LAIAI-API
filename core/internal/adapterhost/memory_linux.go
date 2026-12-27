package adapterhost

import (
	"fmt"
	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
	"os"
)

func withinMemoryLimit(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err != nil {
		return false
	}
	var total, resident uint64
	_, err = fmt.Sscan(string(data), &total, &resident)
	return err == nil && resident*uint64(os.Getpagesize()) <= wire.ResidentLimit
}
