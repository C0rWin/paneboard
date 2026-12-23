# Regenerate the README GIF: go build -o paneboard . && vhs docs/demo.tape
Output docs/demo.gif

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
Sleep 3s

# Walk the inbox: the stuck agent first, then the one that needs an answer.
Down Sleep 1.5s
Type "r" Sleep 1s
Type "Keychain, and fall back to the file when there is no keychain (ssh)." Sleep 800ms
Enter Sleep 2s

# The next waiting session asks to run a command: approve it from the dashboard.
Type "r" Sleep 2s
Type "y" Sleep 2s

# Search the scrollback of every pane.
Type "f" Sleep 400ms
Type "token" Enter Sleep 2.5s
Down Sleep 1.2s
Escape Sleep 1s

# Snooze the docs session for half an hour.
Type "/" Sleep 300ms
Type "docs" Enter Sleep 800ms
Type "z" Sleep 600ms
Enter Sleep 1.5s
Escape Sleep 1.5s

Type "?" Sleep 2.5s
Type "x" Sleep 600ms
Type "q" Sleep 500ms
