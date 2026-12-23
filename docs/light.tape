# Regenerate the light-theme screenshot: go build -o paneboard . && vhs docs/light.tape
Output "/tmp/paneboard-light.gif"

Set Shell "bash"
Set FontSize 15
Set Width 1600
Set Height 860
Set Padding 16
Set Theme "Catppuccin Latte"
Set CursorBlink false

Hide
Type `unset NO_COLOR CI && export PATH="$PWD:$PATH" TERM=xterm-256color COLORTERM=truecolor PS1='$ ' && clear` Enter
Type `mkdir -p /tmp/pb-light/paneboard && echo '[theme]' > /tmp/pb-light/paneboard/config.toml && echo 'name = "light"' >> /tmp/pb-light/paneboard/config.toml` Enter
Type "XDG_CONFIG_HOME=/tmp/pb-light paneboard demo" Enter
Sleep 2s
Type "j" Sleep 400ms
Type "j" Sleep 400ms
Type "j" Sleep 400ms
Type "j" Sleep 400ms
Type "j" Sleep 800ms
Show
Sleep 300ms
Screenshot docs/light.png
Hide
Type "q" Sleep 400ms
