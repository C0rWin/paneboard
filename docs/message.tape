# Regenerate: go build -o paneboard . && vhs docs/message.tape
Output docs/message.gif

Set Shell "bash"
Set FontSize 15
Set Width 1600
Set Height 860
Set Padding 16
Set Theme "Dracula"
Set TypingSpeed 40ms
Set CursorBlink false

Hide
Type `unset NO_COLOR CI && export PATH="$PWD:$PATH" TERM=xterm-256color COLORTERM=truecolor PS1='$ ' && clear` Enter
Show

Type "paneboard demo" Sleep 400ms Enter
Sleep 2000ms

# The OAuth session asks where tokens should live; c opens its plan and reply.
Type "/" Sleep 300ms
Type "oauth" Enter Sleep 1500ms
Type "c" Sleep 2200ms

# Comment on a step of the plan.
Down Sleep 300ms
Down Sleep 300ms
Down Sleep 300ms
Down Sleep 300ms
Down Sleep 700ms
Type "c" Sleep 500ms
Type "Skip the docs, the README covers login." Sleep 400ms
Enter Sleep 1800ms

# And on the lines of the reply it is about, marked with v.
Down Sleep 300ms
Down Sleep 300ms
Down Sleep 600ms
Type "v" Sleep 400ms
Down Sleep 800ms
Type "c" Sleep 500ms
Type "Keychain, and the file only where there is none." Sleep 400ms
Enter Sleep 2000ms

# r puts both in the reply, each quoting what it is about; enter sends it.
Type "r" Sleep 4500ms
Enter Sleep 3000ms
