//go:build !production

package main

import "github.com/aliyun/fc-runtime-go-sdk/fc"

func main() { fc.Start(handle) }
