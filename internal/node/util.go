package node

import "os"

// osHostname 返回主机名，取不到就给空串。
func osHostname() (string, error) {
	return os.Hostname()
}
