package disk

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateRecoveryTarget applies the same physical-drive checks as imaging.
func ValidateRecoveryTarget(sourceDevicePath, outputDir string) error {
	return ValidateOutputPath(sourceDevicePath, outputDir)
}

// ValidateOutputPath checks the nearest existing ancestor before creating an
// output directory. It resolves links, including an alias for the raw device.
// A regular image and its recovered files may safely share a filesystem.
func ValidateOutputPath(source, targetDir string) error {
	return validateOutputPath(source, targetDir, validateRecoveryTargetPlatform)
}

func validateOutputPath(source, targetDir string, validate func(string, string) error) error {
	if strings.TrimSpace(source) == "" || strings.TrimSpace(targetDir) == "" {
		return fmt.Errorf("源盘或输出目录为空")
	}
	if resolved, err := filepath.EvalSymlinks(source); err == nil && looksLikeDevicePath(resolved) {
		source = resolved
	}
	if !looksLikeDevicePath(source) {
		return nil
	}
	dir, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}
	for {
		_, err := os.Lstat(dir)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || dir == filepath.Dir(dir) {
			return fmt.Errorf("无法检查输出路径: %w", err)
		}
		dir = filepath.Dir(dir)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("无法解析输出路径: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("输出路径不是目录: %s", dir)
	}
	return validate(source, resolved)
}
