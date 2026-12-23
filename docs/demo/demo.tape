# Records docs/demo/demo.gif. Run from the repo root:
#
#   vhs docs/demo/demo.tape
#
# Needs vhs, exiftool and Go. Works in /tmp/gophoto-demo with generated
# photos (no real ones) and offline geocoding, so nothing leaves the machine.

Output docs/demo/demo.gif

Require exiftool
Require go

Set Shell "bash"
Set FontSize 15
Set Width 1100
Set Height 720
Set Padding 16
Set TypingSpeed 60ms
Set Theme "Catppuccin Mocha"

Hide
Type "rm -rf /tmp/gophoto-demo && go build -o /tmp/gophoto-demo/bin/gophoto ./cmd/gophoto && go run docs/demo/mkphotos.go /tmp/gophoto-demo/Photos" Enter
Type "export PATH=/tmp/gophoto-demo/bin:$PATH GOPHOTO_OFFLINE=1 GOPHOTO_LOCATIONS_DB=/tmp/gophoto-demo/locations.json PS1='$ ' && cd /tmp/gophoto-demo && clear" Enter
Sleep 3s
Show

Type "ls Photos" Sleep 400ms Enter
Sleep 1.5s
Type "gophoto" Sleep 400ms Enter
Sleep 1.5s
Type "Photos" Sleep 400ms Enter
Sleep 800ms
Type "Library" Sleep 400ms Enter
Sleep 800ms
Type "y" Sleep 400ms Enter
Sleep 4s
Type "y" Sleep 400ms Enter
Sleep 4s
Type "clear && find Library -name '*.jpg' | sort" Sleep 400ms Enter
Sleep 5s
