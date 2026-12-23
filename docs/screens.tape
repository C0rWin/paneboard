# Regenerate the README screenshots: go build -o paneboard . && vhs docs/screens.tape
Output "/tmp/paneboard-screens.gif"

Set Shell "bash"
Set FontSize 15
Set Width 1600
Set Height 860
Set Padding 16
Set Theme "Dracula"
Set TypingSpeed 20ms
Set CursorBlink false

Hide
Type `unset NO_COLOR CI && export PATH="$PWD:$PATH" TERM=xterm-256color COLORTERM=truecolor PS1='$ ' && clear` Enter
Type "paneboard demo" Enter
Sleep 2s

Down Sleep 800ms
Type "r" Sleep 600ms
Type "Keychain, and fall back to the file when there is no keychain (ssh)." Sleep 600ms
Show
Sleep 300ms
Screenshot docs/reply.png
Hide
Escape Sleep 600ms

Type "f" Sleep 300ms
Type "token" Enter Sleep 1.5s
Show
Sleep 300ms
Screenshot docs/search.png
Hide
Escape Sleep 400ms
Type "q" Sleep 400ms
