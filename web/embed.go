package web

import "embed"

//go:embed index.html styles.css app.js manifest.webmanifest sw.js icon.svg
var Assets embed.FS
