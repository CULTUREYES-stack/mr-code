#!/bin/sh
# Runs the tests that use a real screen, mouse and keyboard on three Linux
# desktops without a monitor: X11, Sway, and GNOME on Wayland. For CI only: it
# installs packages.
set -u
export DEBIAN_FRONTEND=noninteractive MRCODE_SCREEN_TEST=1 LANG=C.UTF-8 GTK_A11Y=atspi
sudo apt-get update -q >/dev/null
sudo apt-get install -qy --no-install-recommends dbus-x11 at-spi2-core zenity xvfb openbox xdotool scrot x11-xserver-utils x11-utils \
  sway grim wtype xwayland gnome-shell gjs gir1.2-gtk-4.0 xdg-desktop-portal xdg-desktop-portal-gnome pipewire wireplumber adwaita-icon-theme >/dev/null || exit 1
work=$(mktemp -d)
go test -c -o "$work/screen.test" ./internal/tools || exit 1
tests='TheRealScreen|ReadAndUsedByItsWords|SecondScreen|ClickOnWayland|PasswordField'
cd internal/tools || exit 1
failed=0
fresh() { XDG_RUNTIME_DIR=$(mktemp -d); export XDG_RUNTIME_DIR; chmod 700 "$XDG_RUNTIME_DIR"; }

echo "::group::X11"
fresh
MRCODE_TWO_SCREENS=1 xvfb-run -a -s "-screen 0 1280x800x24" dbus-run-session -- sh -c \
  'openbox & sleep 2; exec "$0" -test.v -test.timeout 5m -test.run "$1"' "$work/screen.test" "$tests" || failed=1
echo "::endgroup::"

echo "::group::Sway"
fresh
cat >"$work/sway.conf" <<END
output HEADLESS-1 resolution 1280x800 position 0 0
output HEADLESS-2 resolution 640x480 position 1280 0
workspace 1 output HEADLESS-1
focus output HEADLESS-1
exec sh -c '"$work/screen.test" -test.v -test.timeout 5m -test.run "$tests" >"$work/sway.log" 2>&1; echo \$? >"$work/sway.code"; swaymsg exit'
END
MRCODE_TWO_SCREENS=1 WLR_BACKENDS=headless WLR_HEADLESS_OUTPUTS=2 WLR_RENDERER=pixman WLR_LIBINPUT_NO_DEVICES=1 \
  timeout 400 dbus-run-session -- sway -c "$work/sway.conf" >"$work/sway.out" 2>&1
cat "$work/sway.log" || tail -50 "$work/sway.out"
[ "$(cat "$work/sway.code")" = 0 ] || failed=1
echo "::endgroup::"

echo "::group::GNOME on Wayland"
fresh
MRCODE_PORTAL_OWNER=1 XDG_CURRENT_DESKTOP=GNOME XDG_SESSION_TYPE=wayland timeout 600 dbus-run-session -- sh -c '
  pipewire >/dev/null 2>&1 & sleep 1; wireplumber >/dev/null 2>&1 &
  gnome-shell --headless --wayland --no-x11 --virtual-monitor 1280x800 >"$2/gnome.out" 2>&1 &
  for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do [ -S "$XDG_RUNTIME_DIR/wayland-0" ] && break; sleep 1; done
  sleep 5
  export WAYLAND_DISPLAY=wayland-0
  dbus-update-activation-environment WAYLAND_DISPLAY XDG_CURRENT_DESKTOP XDG_SESSION_TYPE XDG_RUNTIME_DIR
  # The mouse starts in the corner that opens the overview.
  gsettings set org.gnome.desktop.interface enable-hot-corners false
  # GNOME starts in its overview, where no app is in front.
  gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.freedesktop.DBus.Properties.Set org.gnome.Shell OverviewActive "<false>"
  sleep 2
  "$0" -test.v -test.timeout 5m -test.run "$1"; code=$?
  [ $code = 0 ] || tail -40 "$2/gnome.out"
  exit $code' "$work/screen.test" "$tests" "$work" || failed=1
echo "::endgroup::"
exit $failed
