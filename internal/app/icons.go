package app

import (
	"embed"

	"github.com/egoist/mygo/ui"
)

// The icons are Phosphor's (MIT, icons/LICENSE), in its regular weight, and
// filled for the transport controls. Only the icons in use are embedded.
//
//go:embed icons/*.svg
var iconFiles embed.FS

func icon(name string) *ui.SVG {
	data, err := iconFiles.ReadFile("icons/" + name + ".svg")
	if err != nil {
		panic(err)
	}
	return ui.MustParseSVG(data)
}

var (
	iconHome       = icon("house")
	iconAlbums     = icon("vinyl-record")
	iconComposers  = icon("feather")
	iconPerformers = icon("users-three")
	iconGenres     = icon("music-notes")
	iconLabels     = icon("tag")
	iconFavorites  = icon("heart") // also a favorite toggle that is off

	iconBack    = icon("caret-left")
	iconForward = icon("caret-right")
	iconSearch  = icon("magnifying-glass")
	iconMenu    = icon("caret-down")       // a button opening a menu
	iconMore    = icon("dots-three")       // a menu of more actions
	iconRedraw  = icon("arrows-clockwise") // draws another selection
	iconSort    = icon("arrows-down-up")   // the sort in a narrow top bar
	iconFilter  = icon("funnel-simple")    // the filter menu in a narrow top bar
	iconCovers  = icon("squares-four")     // the cover size of the album grids

	iconFavorited = icon("heart-fill") // a favorite toggle that is on
	iconClose     = icon("x")

	// The buttons on a cover that move it into the sidebar and back.
	iconCoverToSidebar = icon("caret-up")
	iconCoverToBar     = icon("caret-down")

	iconShuffle   = icon("shuffle")
	iconPrevious  = icon("skip-back-fill")
	iconPlay      = icon("play-fill")
	iconPause     = icon("pause-fill")
	iconNext      = icon("skip-forward-fill")
	iconRepeat    = icon("repeat")
	iconRepeatOne = icon("repeat-once")
	iconQueue     = icon("queue")

	// A search result's actions, beside its text.
	iconPlayResult = icon("play")
	iconPlayNext   = icon("rows-plus-top")
	iconAddToQueue = icon("rows-plus-bottom")

	iconVolumeHigh = icon("speaker-high")
	iconVolumeLow  = icon("speaker-low")
	iconVolumeNone = icon("speaker-none") // at volume 0
	iconMuted      = icon("speaker-x")
)
