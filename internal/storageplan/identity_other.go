//go:build !darwin && !linux && !windows

package storageplan

import (
	"errors"
	"os"
	"time"
)

const readFlags = os.O_RDONLY

func accessTime(os.FileInfo) time.Time { return time.Time{} }

func eligible(os.FileInfo, os.FileInfo) bool { return false }
func identity(string, os.FileInfo, *os.File) (string, error) {
	return "", errors.New("当前系统不支持核对文件身份")
}

func dirID(*os.File) (string, error) { return "", errors.New("不支持目标目录校验") }

func setModified(*os.File, int64) error { return errors.New("当前系统不支持还原文件时间") }
