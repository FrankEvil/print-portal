# Trusted image code, not generated configuration. Sourced by /entrypoint.sh.
# Files in the private mount are *data*, never shell commands.
load_fnos_direct_env() {
  [ "${PRINT_PORTAL_AUTH_MODE:-}" = fnos ] && [ -n "${PRINT_PORTAL_DIRECT_CONFIG_DIR:-}" ] || return 0
  config_dir=$PRINT_PORTAL_DIRECT_CONFIG_DIR
  export PRINT_PORTAL_DIRECT_ENABLED=false
  export ADMIN_TOKEN_FILE="$config_dir/admin-token"
  unset PRINT_PORTAL_DIRECT_PUBLIC_URL
  [ -d "$config_dir" ] && [ ! -L "$config_dir" ] || return 0
  [ -f "$config_dir/enabled" ] && [ ! -L "$config_dir/enabled" ] || return 0
  case "$(cat "$config_dir/enabled" 2>/dev/null)" in
    true) ;;
    false) return 0 ;;
    *) printf '%s\n' 'Direct is disabled: invalid package setting.' >&2; return 0 ;;
  esac
  # Secret validation and URL parsing belong to printd. Do not import or print
  # the secret here. A malformed private mount must not take the gateway down.
  if [ ! -f "$ADMIN_TOKEN_FILE" ] || [ -L "$ADMIN_TOKEN_FILE" ] || [ ! -r "$ADMIN_TOKEN_FILE" ]; then
    printf '%s\n' 'Direct is disabled: credential file is missing or unreadable.' >&2
    return 0
  fi
  if [ -e "$config_dir/public-url" ] || [ -L "$config_dir/public-url" ]; then
    if [ ! -f "$config_dir/public-url" ] || [ -L "$config_dir/public-url" ] ||
       ! PRINT_PORTAL_DIRECT_PUBLIC_URL="$(cat "$config_dir/public-url" 2>/dev/null)"; then
      printf '%s\n' 'Direct is disabled: invalid public address file.' >&2
      return 0
    fi
    export PRINT_PORTAL_DIRECT_PUBLIC_URL
  fi
  export PRINT_PORTAL_DIRECT_ENABLED=true
}
