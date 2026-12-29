# Design

This document records Attacca's settled product, interaction, and visual decisions along with their reasons. Update it before changing direction. Specific measurements, colours, and type sizes live in `internal/app/tokens.go`.

## Principles

1. **Keep the app uncluttered.** Add a browse entry, control, or setting only when the listener needs it. A setting exists only for something the user must choose.
2. **Every optional tag is optional.** When a tag is absent, the element that displays it disappears cleanly and the layout stays complete. Attacca never guesses metadata by parsing free text, with the single exception of stripping a matching work prefix from movement titles.
3. **English UI in sentence case.** Menu items use title case to match the operating system.

## Scope

Included:

- Home, an album grid, and an album page
- Browsing by composer, performer, genre, and label, plus favorite albums
- Command palette (`Cmd+K` / `Ctrl+K`), in-page filter (`Cmd+F` / `Ctrl+F`), context menus, and a Get Info panel for albums and tracks
- Player bar, play queue panel, expandable sidebar cover, and full-window Now Playing view
- Built-in gapless audio engine, system Now Playing and media keys, play reporting, favorites, session restore, and a Settings window

Deliberately excluded:

- Lyrics, playlists, radio, star ratings, multiple servers, external playback backends, remote control, and a flat list of all tracks
- DSD, Opus, APE, WavPack, and multichannel (>2 channels) playback

A cross-album works view is deferred because it relies on exact work-name matching across albums.

## Screens and Behaviour

### Sidebar and navigation

- **Search** sits at the top of the sidebar as an action that opens the command palette, separated from destinations and never shown as selected.
- Destinations: Home, Albums, Composers, Performers, Genres, Labels, Favorites.
- The sidebar edge drags between 180 and 320 DIPs (double-click resets to 216, persisted in `settings.json`). In narrow windows the sidebar yields so the page keeps its minimum working width.
- The current album cover can move between the player bar and the bottom of the sidebar via a hover button on the cover (persisted in `settings.json`).

### Loading the library

- The library refreshes by itself (see `docs/architecture.md`), so there is no refresh or rescan command.
- When no library can be shown because loading failed, the page says why and offers **Try again** and **Open Settings**.
- When a refresh fails while a library is shown, the library stays and only the Settings window reports the failure: a server that is briefly out of reach should not interrupt listening, and a later check tries again.

### Home

- Three album-only rows: **Recently played**, **Recently added**, and **Explore**. Rows show as many cards as fit without horizontal scrolling.
- Recently played is hidden until at least one album has been played.
- Explore is a random selection with a redraw button and keeps its current selection when the library refreshes.

### Albums and cover display

- Cards show cover, album name (at most two lines, avoiding a single orphan word on the second line), album artists (one line, truncated with tooltip), and one unlabelled year. The artists line is required because classical recordings frequently share album titles.
- **Card year fallback**: release year, then original release year, then last recording year; albums with none show no year and sort last. Labelled dates (Recorded, Released) never substitute one kind for another.
- **Filters and sizing**: Top bar holds the filter menu (period and series/`grouping`, shown only when the library has those tags), sort control, cover size menu (Small / Medium / Large, persisted, applying to all grids except Home), and in-page filter field.
- **Cover aspect ratio**: Grid cells crop covers within 5% of square to fill the cell; covers further from square show whole. All larger views always show the full cover. Small covers scale up to fill their slot so every cover in a view aligns to one size.

### Indexes (Composers, Performers, Genres, Labels)

- Set like a book index in multi-column serif blocks (read down one column, then the next; last block balanced) with album counts at the right edge.
- No artist photos: composers and orchestras rarely have reliable images, and a wall of placeholders degrades the page.
- People sort and group under initial letters by their library sort name (falling back to display name without guessing name inversion). Non-capitalized scripts file under `#`.
- **Performers** combines conductors, ensembles, and soloists with a role filter that appears only when the library contains at least two kinds.
- Entry pages list the entry's albums newest first with the grid's sort, cover size, and filter controls.

### Album page and work grouping

- The album name comes from Navidrome's native API because the Subsonic API appends edition text to the name.
- **Header**: Cover (click to enlarge), wrapped album title, credits, labelled recording and release years, label and catalogue number, edition (`albumversion`), series (`grouping`), genres, track count, duration to the nearest minute, and audio format. Every composer, performer, label, genre, and series in the header and sleeve facts links to its page (or to the album grid filtered by series).
- **Credits order**: Album artists appear in tagged order with their participant roles (`conductor`, instrument, `orchestra`, etc.). Libraries without roles get a plain list with no special case. Wherever else performers appear (work headings, player bar, queue, Now Playing, palette), header artists come first in header order followed by remaining track performers. Long credit lists collapse past roughly six names with an expand control.
- **Work grouping**: Consecutive tracks sharing a `work` tag form a group with a clickable heading (work name and total duration) that plays the work. Single-track works render as one row without a heading. A whole-work track without movement text stays its own group so adjacent complete recordings of the same work do not merge.
- **Disc boundaries**: Works never split across discs. A disc divider appears between works; a disc change inside a work adds a quiet inline label at the movement without breaking the group. Tracks without a `work` tag render as a flat list with disc dividers.
- **Movement titles**: Derived by stripping the matching work prefix from the track title, falling back to `movementname`, then the full title. The `movement` number tag is omitted because multi-track movements repeat it. Long titles wrap and never truncate.
- **Per-work performers**: Shown on work headings only when works on the album have different performers (common on box sets and compilations).

### Favorites

- Favorites apply to albums. Toggling updates the UI immediately and sends requests in order.
- If the server rejects the latest change, the heart reverts to the last accepted state and an 8-second toast reports the error. Favorites do not use the playback error strip because its Retry action resumes playback.

### Playback, queue, and Now Playing

- **Queue model**:
  - Play replaces the queue without confirmation. Double-clicking a track or clicking a work heading queues the whole album starting at that track.
  - Play Next appends to an ordered up-next block directly after the current track (preserved under shuffle). Add to Queue appends at the end.
  - Shuffle permutes play order starting from the current track without altering the displayed queue order. Repeat cycles through off, all, and one.
  - Previous restarts the current track after 10 seconds of playback, otherwise moves to the previous track. Reaching the end with repeat off stops and resets to the first entry.
- **Play reporting**: Reports now playing after 2 seconds; submits a play at 75% of track duration or 240 seconds, whichever comes first.
- **Player bar**: Shows track work/movement (links to album), composers and performers (links, counted past three composers), transport and seek bar (seeking commits on release), audio format (showing `→ <rate>` when the output device plays at a different sample rate), queue toggle, mute, and volume slider (numeric value shown only while hovered, dragged, or focused). A playback error strip with Retry and Close sits above the bar and clears when playback resumes.
- **Queue panel**: Docks on the right edge, narrowing the page. Groups consecutive tracks of one work from one album under a work heading and shows a single album thumbnail at the start of each consecutive album run. Auto-scrolls to the current track unless the pointer is over the panel. Supports drag reordering, double-click to play, and keyboard deletion.
- **Now Playing**: Covers the full window on the plain canvas with a large cover and transport controls on the left and a concert-programme column on the right (composer, work, movements from the track's album, performers, album facts). Clicking a movement plays the album from there.

### Command palette, context menus, and Get Info

- **Command palette** (`Cmd+K` / `Ctrl+K`): Floating panel (no window dim) searching the local library as you type. Case- and accent-insensitive word-prefix matching, with substring matching for CJK. Grouped in order: composers, performers, albums, works, labels, tracks (up to 5 each; tracks omitted when their work already matches). People rank first because queries naming a person usually target that person. Enter opens the page; `Cmd+Enter` / `Ctrl+Enter` plays it; icon buttons on the selected row offer Play, Play Next, and Add to Queue.
- **Context menus**: Native menus on album cards, album page More button, work headings, tracks, and queue rows.
- **Get Info** (`Cmd+I` / `Ctrl+I`): Scrimmed overlay showing fixed fields, Credits by role, and raw Tags (all selectable and copyable), covering tags not used for browsing (such as barcode or ISRC).

### Keyboard and focus

- `Space` plays and pauses via a root/layer key handler that yields to text inputs, preventing focused buttons from intercepting it.
- Tab order flows sidebar → top bar → page → queue panel → player bar. Lists, grids, indexes, the album programme, the queue, and Now Playing movements are each one Tab stop with arrow/Home/End navigation.
- Keyboard row selection uses the hover plate only while keyboard-driven and never uses the accent colour (reserved for the playing track).
- Text fields use neutral focus outlines, carets, and selections because red reads as invalid input.
- `Escape` dismisses the topmost overlay or clears a focused filter field; in an empty filter field it releases the focus.

### Updates

- Attacca checks for a new version shortly after launch and then daily, and shows its release notes in MyGo's update window, where the user installs, postpones, or skips it. **Check for Updates…** (App menu on macOS, Help elsewhere) checks on request. Nothing installs without a confirmation unless the user ticks automatic installation in that window; such updates take effect at the next launch and never interrupt playback.

### Settings

- Separate window (`Cmd+,` / `Ctrl+,`) with Server (address, user, password, optional OpenSubsonic API key; saved only after a successful connection) and, on macOS only, Audio (output device and sample-rate matching, off by default).

## Visual Language

Attacca is designed like a printed concert programme: book serif for music names and page titles, system sans for controls and movement rows, flat warm-neutral surfaces separated by hairlines, and album covers as the main colour on screen. All concrete values live in `internal/app/tokens.go`.

- **Typography**: System serif (New York + Songti SC on macOS, Sitka Text + SimSun on Windows, fontconfig `serif` on Linux) for album, work, and page titles; system sans for everything else. Tabular figures for durations, years, and audio formats. Negative tracking applies to Latin text at 20 pt and above, never to CJK. Musical names avoid line breaks before spaced dashes, after "No."/"Op."/catalogue prefixes, or inside keys such as "E-flat major".
- **Colour**: Warm-tinted OKLCH neutrals in both light and dark themes (following the system appearance). Tertiary text maintains at least 4.5:1 contrast on every surface because it carries data (counts, labels, durations). One accent colour, a rubric red, marks only the playing track, favorites, and non-text focus rings; it never fills large areas.
- **Shape and depth**: One corner-radius scale across thumbnails, covers, controls, and floating panels. Covers carry a subtle outline and soft shadow as physical objects; floating panels carry a shadow; everything else stays flat.
- **Motion**: Only pointer actions animate (hover transitions, newly downloaded cover fade-in, card-to-album cover transition, and cover-to-Now-Playing expansion). Keyboard navigation, filtering, sorting, and layout changes are instant. Nothing overshoots, staggers, or loops during playback. Under Reduce Motion, moving transitions become fades.
- **Icons**: Phosphor regular weight, with filled variants for transport controls (`internal/app/icons/`). The app icon is four fanned paper sheets generated by `assets/icon/build.py`.
