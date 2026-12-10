#!/bin/sh
set -eu

. /usr/local/lib/print-portal/fnos-direct-env.sh
load_fnos_direct_env

# ---------------------------------------------------------------------------
# Print Portal container entrypoint: CUPS (127.0.0.1:631) + IPP gateway (8631)
# ---------------------------------------------------------------------------
mkdir -p /app/data /etc/cups /var/spool/cups /var/log/cups /run/cups /opt/print-portal/web

# App Center stores the cups-etc volume with restrictive modes; CUPS filters
# run as the lp user and must be able to read the PPD files.
chmod 755 /etc/cups /etc/cups/ppd 2>/dev/null || true
chmod 644 /etc/cups/ppd/*.ppd /etc/cups/cups-files.conf 2>/dev/null || true

# Keep an existing cupsd.conf compatible with the IPP gateway split.
if [ -f /etc/cups/cupsd.conf ]; then
  sed -i 's/^Listen 0\.0\.0\.0:8631$/Listen 127.0.0.1:631/' /etc/cups/cupsd.conf
  sed -i 's/^Browsing Off$/Browsing On/' /etc/cups/cupsd.conf
fi

# Generate a minimal cupsd.conf on first run. The file lives on the
# cups-etc volume, so user changes survive container restarts.
if [ ! -f /etc/cups/cupsd.conf ]; then
  cat > /etc/cups/cupsd.conf <<'EOF'
LogLevel warn
MaxJobs 500
Listen 127.0.0.1:631
ServerName print-portal
WebInterface No
Browsing On
DefaultShared Yes

<Location />
  Order allow,deny
  Allow all
</Location>

<Location /admin>
  Order allow,deny
  Allow localhost
</Location>

<Location /admin/conf>
  Order allow,deny
  Allow localhost
</Location>
EOF
fi

# Minimal cups-files.conf is required when /etc/cups is a fresh volume.
if [ ! -f /etc/cups/cups-files.conf ]; then
  cat > /etc/cups/cups-files.conf <<'EOF'
User lp
Group lp
SystemGroup root lpadmin
AccessLog /var/log/cups/access_log
ErrorLog /var/log/cups/error_log
PageLog /var/log/cups/page_log
EOF
fi

# Start CUPS in the foreground as a child process. The umask makes root-owned
# spool files group-readable for CUPS filters running as lp.
(umask 0007; exec cupsd -f) &
CUPS_PID=$!

# CUPS creates spool files as root:lp with mode 0600 in this container setup.
# Filters run as lp, so keep newly created job files readable by lp. Prefer
# inotify (no polling race); fall back to a tight chmod loop.
if command -v inotifywait >/dev/null 2>&1; then
  (
    inotifywait -m -e create,moved_to --format '%w%f' /var/spool/cups 2>/dev/null |
      while IFS= read -r f; do
        case "$f" in
          */d*) chmod 0644 "$f" 2>/dev/null || true ;;
        esac
      done
  ) &
else
  (
    while :; do
      for f in /var/spool/cups/d*; do
        [ -f "$f" ] && chmod 0644 "$f" 2>/dev/null || true
      done
      sleep 0.5
    done
  ) &
fi
SPOOL_PERM_PID=$!

# Wait for the scheduler before starting the web service.
i=0
while [ "$i" -lt 60 ]; do
  if lpstat -r >/dev/null 2>&1; then
    break
  fi
  i=$((i + 1))
  sleep 0.5
done

/usr/local/bin/printd &
PRINTD_PID=$!

cleanup() {
  status=${1:-0}
  kill -TERM "$PRINTD_PID" 2>/dev/null || true
  kill -TERM "$CUPS_PID" 2>/dev/null || true
  kill "$SPOOL_PERM_PID" 2>/dev/null || true
  wait "$PRINTD_PID" 2>/dev/null || true
  wait "$CUPS_PID" 2>/dev/null || true
  exit "$status"
}
trap 'cleanup 0' TERM INT QUIT

# Keep the real exit status so a crashed web service is visible to Docker.
status=0
wait "$PRINTD_PID" || status=$?
cleanup "$status"
