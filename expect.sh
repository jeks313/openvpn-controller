#!/usr/bin/expect -f

set timeout -1
# Only one session runs at a time, so any ovpn device here belongs to a dead
# one (openvpn killed without its teardown). Left in place it keeps the
# tunnel's routes, and the new session comes up as tun1 instead of tun0.
if {[catch {exec ip -o link show type ovpn | awk -F {: } {{print $2}}} devs]} { set devs "" }
foreach dev [split $devs "\n"] {
    if {$dev ne ""} { catch {exec ip link del $dev} }
}
# dns-split-updown keeps the tunnel's DNS to the work domains (see that file).
# --ping/--ping-exit: a silent tunnel exits after a minute instead of stalling
# for hours with its DNS still claimed (2026-12-02: 11.5h up, then silent and
# never exited). Exit, not restart: a restart asks for a new one-time password
# that nobody is there to type. A pushed ping-restart is ignored for the same
# reason.
spawn openvpn --config /etc/openvpn-controller/cadc.ovpn --script-security 2 --dns-updown /app/dns-split-updown --ping 10 --ping-exit 60 --pull-filter ignore ping-restart
interact
# Reap openvpn before exiting. Without this it is orphaned to PID 1 (the
# controller, which never reaps strangers) and every session leaves a
# <defunct> openvpn behind. Pass its exit status up as ours.
set code [lindex [wait] 3]
if {![string is integer -strict $code]} { set code 1 }
exit $code
