package nodes

import (
	"os"
	"strconv"
	"strings"
	"sync"
)

// Метрики хоста читаем напрямую из /proc — это дёшево и не требует зависимостей.
// На системах без procfs (например, macOS при локальной разработке) вернём нули.

var cpuPrev struct {
	sync.Mutex
	total, idle uint64
	ready       bool
}

// hostUsage возвращает загрузку CPU в процентах и использование памяти в байтах.
func hostUsage() (cpuPercent float64, memUsed, memTotal int64) {
	cpuPercent = readCPU()
	memUsed, memTotal = readMem()
	return
}

func readCPU() float64 {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	line := ""
	for _, l := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(l, "cpu ") {
			line = l
			break
		}
	}
	if line == "" {
		return 0
	}
	fields := strings.Fields(line)[1:]
	var total, idle uint64
	for i, f := range fields {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			continue
		}
		total += v
		// 4-е и 5-е поля — idle и iowait.
		if i == 3 || i == 4 {
			idle += v
		}
	}

	cpuPrev.Lock()
	defer cpuPrev.Unlock()
	if !cpuPrev.ready {
		cpuPrev.total, cpuPrev.idle, cpuPrev.ready = total, idle, true
		return 0
	}
	dTotal := float64(total - cpuPrev.total)
	dIdle := float64(idle - cpuPrev.idle)
	cpuPrev.total, cpuPrev.idle = total, idle
	if dTotal <= 0 {
		return 0
	}
	usage := (dTotal - dIdle) / dTotal * 100
	if usage < 0 {
		return 0
	}
	if usage > 100 {
		return 100
	}
	return usage
}

func readMem() (used, total int64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	vals := map[string]int64{}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		vals[parts[0]] = v * 1024 // значения в килобайтах
	}
	total = vals["MemTotal"]
	available := vals["MemAvailable"]
	if available == 0 {
		available = vals["MemFree"] + vals["Buffers"] + vals["Cached"]
	}
	used = total - available
	if used < 0 {
		used = 0
	}
	return used, total
}
