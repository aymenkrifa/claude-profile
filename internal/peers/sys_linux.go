package peers

import (
	"bytes"
	"os"
	"strconv"
)

// origin reads CLAUDE_CONFIG_DIR from the environment the process started
// with. Only a process of the same user is readable, which every Claude
// session of this user is.
func origin(pid int) string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return ""
	}
	for _, kv := range bytes.Split(data, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte("CLAUDE_CONFIG_DIR=")); ok {
			return string(v)
		}
	}
	return ""
}
