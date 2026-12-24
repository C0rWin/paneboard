# Regenerate: go build -o paneboard . && vhs docs/broadcast.tape
Output docs/broadcast.gif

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

# Mark four sessions; the one with a dialog open is skipped and stays marked.
Down Sleep 600ms
Space Sleep 700ms
Down Sleep 400ms
Space Sleep 700ms
Down Sleep 300ms
Down Sleep 400ms
Space Sleep 700ms
Down Sleep 300ms
Down Sleep 300ms
Down Sleep 400ms
Space Sleep 1200ms
Type "r" Sleep 1200ms
Type "Rebase on main and rerun the tests before you push." Sleep 800ms
Enter Sleep 3500ms
Escape Sleep 1500ms
Type "q" Sleep 500ms
