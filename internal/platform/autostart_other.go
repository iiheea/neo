//go:build !windows

package platform

import "fmt"

func SetAutoStart(enabled bool) error { return fmt.Errorf("此平台尚未实现登录启动") }
