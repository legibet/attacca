# Changelog

## 0.2.1

- When the library fails to load, the page says why in plain words and offers **Try again** and **Open Settings**.
- Filtering albums, composers, performers, genres, and labels is faster in large libraries.
- Built with Go 1.27.5, which fixes security issues in its networking and JSON code.

## 0.2.0

- Attacca now updates itself: it checks for new versions daily, shows what changed, and installs after you confirm. **Check for Updates…** is in the app menu on macOS and in Help on Linux and Windows. Copies from the `.deb` and `.rpm` packages still update through a new package.
- Install on macOS, Linux, or Windows with one command; see the README.
- On macOS, the first launch of this version may ask for access to the server password in your Keychain. Choose Always Allow; later updates will not ask again.

## 0.1.1

- Updated MyGo to v1.0.0-beta.15.
- Pressing Escape in an empty filter field releases the focus, so Space controls playback again.
- Clicking the title bar keeps the focus where it was.

## 0.1.0

- Initial release.
