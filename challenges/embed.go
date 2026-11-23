// Package challenges embeds the challenge catalog into the kc binary.
package challenges

import "embed"

// FS holds categories.yaml and every <category>/<resource>/<id>/ directory.
//
//go:embed categories.yaml all:workloads all:config all:networking all:storage all:security all:policy all:scheduling all:autoscaling all:helm all:cilium all:extensibility all:cluster all:operations all:capstone
var FS embed.FS
