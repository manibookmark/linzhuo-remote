package assets

import "embed"

// Brand contains Linzhuo's interface artwork and its separately licensed Yongle font.
//
//go:embed brand/linzhuo-logo.png brand/linzhuo-app-icon.png brand/Yongle-SCCommon.ttf brand/OFL-Yongle.txt
var Brand embed.FS
