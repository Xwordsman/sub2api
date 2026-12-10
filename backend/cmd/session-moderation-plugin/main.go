package main

import (
	"github.com/Wei-Shaw/sub2api/internal/sessionmoderation"
	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
)

func main() { pluginv1.Serve(sessionmoderation.NewPlugin()) }
