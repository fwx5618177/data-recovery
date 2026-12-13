//go:build !darwin && !windows

package disk

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func mountedDeviceForPath(path string) (string, error) {
	cleanPath := filepath.Clean(path)
	args := [][]string{
		{"-P", cleanPath},
		{cleanPath},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, argList := range args {
		cmd := exec.CommandContext(ctx, "/bin/df", argList...)
		output, err := cmd.Output()
		if err != nil {
			continue
		}

		device := parseMountedDevice(string(output))
		if device != "" {
			return device, nil
		}
	}

	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "", fmt.Errorf("df 未返回可识别的挂载设备")
}

func parseMountedDevice(output string) string {
	scanner := bufio.NewScanner(strings.NewReader(output))
	lineNumber := 0
	lastDevice := ""

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		lineNumber++
		if lineNumber == 1 {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}

		lastDevice = fields[0]
	}

	return lastDevice
}
