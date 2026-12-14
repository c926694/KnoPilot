package testdata

import "embed"

//go:embed enterprise/* wiki/* formats/* eval/*
var FS embed.FS
