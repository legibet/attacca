package library

import (
	"cmp"
	"slices"
)

// SortByName sorts albums by name.
func SortByName(albums []*Album) {
	slices.SortStableFunc(albums, byName)
}

// SortByRecentlyAdded sorts albums newest first.
func SortByRecentlyAdded(albums []*Album) {
	slices.SortStableFunc(albums, func(x, y *Album) int {
		return cmp.Or(y.Added.Compare(x.Added), byName(x, y))
	})
}

// SortByYear sorts albums by their Year, newest first. Albums without one
// come last, as 0 is the least year.
func SortByYear(albums []*Album) {
	slices.SortStableFunc(albums, func(x, y *Album) int {
		return cmp.Or(cmp.Compare(y.Year, x.Year), byName(x, y))
	})
}

// SortByRecentlyPlayed sorts albums by when they were last played, most
// recent first. Albums never played come last.
func SortByRecentlyPlayed(albums []*Album) {
	slices.SortStableFunc(albums, func(x, y *Album) int {
		return cmp.Or(y.LastPlayed.Compare(x.LastPlayed), byName(x, y))
	})
}

func byName(x, y *Album) int {
	return cmp.Or(cmp.Compare(x.sortName, y.sortName), cmp.Compare(x.ID, y.ID))
}
