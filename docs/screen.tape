# Regenerate: go build -o paneboard . && vhs docs/screen.tape
Output docs/screen.gif

Set Shell "bash"
Set FontSize 15
Set Width 1600
Set Height 860
Set Padding 16
Set Theme "Dracula"
Set TypingSpeed 45ms
Set CursorBlink false

Hide
Type `unset NO_COLOR CI && export PATH="$PWD:$PATH" TERM=xterm-256color COLORTERM=truecolor PS1='$ ' && clear` Enter
Show

Type "paneboard demo" Sleep 400ms Enter
Sleep 2500ms

# The screen keeps its rows next to the details; s gives it the whole pane.
Type "/" Sleep 300ms
Type "terraform" Enter Sleep 2500ms
Type "s" Sleep 2500ms
Ctrl+U Sleep 1500ms
Ctrl+U Sleep 1500ms
Ctrl+D Sleep 1200ms
Ctrl+D Sleep 1200ms
Type "s" Sleep 1500ms
Escape Sleep 600ms

# A pending approval, read in full before answering.
Type "/" Sleep 300ms
Type "web" Enter Sleep 2s
Type "s" Sleep 3s
Escape Sleep 800ms
Escape Sleep 600ms
Type "q" Sleep 500ms
