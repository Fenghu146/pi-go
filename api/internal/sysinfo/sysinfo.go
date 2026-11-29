package sysinfo

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Disk struct {
	TotalBytes int64 `json:"total_bytes"`
	FreeBytes  int64 `json:"free_bytes"`
}

// System is the machine view shown on the status page.
type System struct {
	MemTotalMB     int     `json:"mem_total_mb"`
	MemAvailableMB int     `json:"mem_available_mb"`
	SwapFreeMB     int     `json:"swap_free_mb"`
	Load1          float64 `json:"load1"`
	UptimeSec      int64   `json:"uptime_sec"`
	CPUs           int     `json:"cpus"`
	Kernel         string  `json:"kernel"`
	Root           Disk    `json:"disk_root"`
	Workspace      Disk    `json:"disk_workspace"`
}

func Read(workspace string) System {
	s := System{CPUs: runtimeCPUs()}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 2 {
				continue
			}
			v, _ := strconv.ParseInt(fields[1], 10, 64)
			switch strings.TrimSuffix(fields[0], ":") {
			case "MemTotal":
				s.MemTotalMB = int(v / 1024)
			case "MemAvailable":
				s.MemAvailableMB = int(v / 1024)
			case "SwapFree":
				s.SwapFreeMB = int(v / 1024)
			}
		}
		f.Close()
	}
	s.Load1 = readLoad1()
	s.UptimeSec = readUptime()
	s.Kernel = readKernel()
	s.Root = statfs("/")
	s.Workspace = statfs(workspace)
	return s
}

func readLoad1() float64 {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(raw))
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	return v
}

func readUptime() int64 {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(raw))
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	return int64(v)
}

func readKernel() string {
	raw, err := os.ReadFile("/proc/version")
	if err != nil {
		return "unknown"
	}
	line := strings.TrimSpace(string(raw))
	if len(line) > 160 {
		line = line[:160]
	}
	return line
}

func statfs(path string) Disk {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return Disk{}
	}
	bs := int64(st.Bsize)
	return Disk{TotalBytes: int64(st.Blocks) * bs, FreeBytes: int64(st.Bavail) * bs}
}

func runtimeCPUs() int {
	n := 0
	if f, err := os.Open("/proc/cpuinfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "processor") {
				n++
			}
		}
		f.Close()
	}
	return n
}

// VersionFile reads a one-line version stamp such as /opt/pigo/VERSION.
func VersionFile(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "unknown"
	}
	lines := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)
	if len(lines) == 0 || lines[0] == "" {
		return "unknown"
	}
	return strings.TrimSpace(lines[0])
}

func Uptime() time.Duration { return time.Duration(readUptime()) * time.Second }
