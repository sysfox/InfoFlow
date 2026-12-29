#!/usr/bin/env bash
set -euo pipefail

# InfoFlow unified cross-platform test runner (Linux / macOS / POSIX Bash).
#
# Usage:
#   ./tests/run-all.sh [--mode unit|integration|e2e|all] [--coverage] [--parallel N] [--keep-containers] [--skip-build] [--project-name NAME]

MODE="unit"
COVERAGE=0
KEEP_CONTAINERS=0
SKIP_BUILD=0
PARALLEL="${INFOFLOW_TEST_PARALLEL:-}"
PROJECT_NAME="${INFOFLOW_TEST_PROJECT:-infoflow-test}"

usage() {
  cat <<'EOF'
InfoFlow Unified Test Runner

Usage:
  ./tests/run-all.sh [options]

Options:
  --mode <MODE>           unit | integration | e2e | all (default: unit)
  --coverage              Collect coverage reports for backend Go and frontend Vitest
  --parallel <N>          Bound Go (-p) and Cargo (-j) test workers (or set INFOFLOW_TEST_PARALLEL)
  --keep-containers       Keep isolated Docker Compose containers running after tests
  --skip-build            Skip --build when starting fullstack containers
  --project-name <NAME>   Docker Compose project name (default: infoflow-test)
  -h, --help              Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --mode)
      [[ $# -ge 2 ]] || { echo "[FAIL] --mode requires an argument" >&2; exit 2; }
      MODE="$2"
      shift 2
      ;;
    --coverage)
      COVERAGE=1
      shift
      ;;
    --parallel)
      [[ $# -ge 2 ]] || { echo "[FAIL] --parallel requires an argument" >&2; exit 2; }
      PARALLEL="$2"
      shift 2
      ;;
    --keep-containers)
      KEEP_CONTAINERS=1
      shift
      ;;
    --skip-build)
      SKIP_BUILD=1
      shift
      ;;
    --project-name)
      [[ $# -ge 2 ]] || { echo "[FAIL] --project-name requires an argument" >&2; exit 2; }
      PROJECT_NAME="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "[FAIL] Unknown option: $1 (try --help)" >&2
      exit 2
      ;;
  esac
done

case "$MODE" in
  unit|integration|e2e|all) ;;
  *)
    echo "[FAIL] Invalid --mode '$MODE'. Expected one of: unit, integration, e2e, all." >&2
    exit 2
    ;;
esac

if [[ -n "$PARALLEL" ]] && ! [[ "$PARALLEL" =~ ^[1-9][0-9]*$ ]]; then
  echo "[FAIL] Invalid parallel value '$PARALLEL'. Expected a positive integer." >&2
  exit 2
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
COMPOSE_FILE="${SCRIPT_DIR}/docker-compose.test.yml"
REPORTS_DIR="${SCRIPT_DIR}/reports"

PG_PORT="${INFOFLOW_TEST_PG_PORT:-15432}"
REDIS_PORT="${INFOFLOW_TEST_REDIS_PORT:-16379}"
API_PORT="${INFOFLOW_TEST_API_PORT:-18080}"
WEB_PORT="${INFOFLOW_TEST_WEB_PORT:-13000}"

COMPOSE_STARTED=0
STEP_NAMES=()
STEP_STATUSES=()
STEP_DURATIONS=()
FAILED_COUNT=0
TOTAL_START="$(date +%s)"

if command -v python3 >/dev/null 2>&1; then
  PYTHON_BIN="python3"
elif command -v python >/dev/null 2>&1; then
  PYTHON_BIN="python"
else
  PYTHON_BIN=""
fi

stop_test_stack() {
  if [[ "$COMPOSE_STARTED" -eq 0 ]]; then
    return 0
  fi
  echo "[INFO] Tearing down isolated Docker Compose stack (${PROJECT_NAME})..."
  docker compose -p "$PROJECT_NAME" -f "$COMPOSE_FILE" \
    --profile deps --profile fullstack --profile agent-e2e \
    down -v --remove-orphans || true
  COMPOSE_STARTED=0
}

cleanup() {
  if [[ "$COMPOSE_STARTED" -eq 1 ]]; then
    if [[ "$KEEP_CONTAINERS" -eq 1 ]]; then
      echo "[WARN] --keep-containers set; leaving Docker Compose project '${PROJECT_NAME}' running."
      echo "[INFO] Clean up manually with: docker compose -p ${PROJECT_NAME} -f tests/docker-compose.test.yml --profile fullstack down -v --remove-orphans"
    else
      stop_test_stack
    fi
  fi
}

trap cleanup EXIT INT TERM

start_test_stack() {
  local profile="$1"
  local build_flag="$2"
  COMPOSE_STARTED=1
  local cmd=(docker compose -p "$PROJECT_NAME" -f "$COMPOSE_FILE" --profile "$profile" up -d)
  if [[ "$build_flag" -eq 1 ]]; then
    cmd+=(--build)
  fi
  cmd+=(--wait)
  "${cmd[@]}"
}

run_step() {
  local name="$1"
  local workdir="$2"
  shift 2

  echo ""
  echo "================================================================"
  echo "[INFO] Running step: ${name}"
  echo "================================================================"

  local start_ts end_ts elapsed status
  start_ts="$(date +%s)"

  if (cd "$workdir" && "$@"); then
    status="PASS"
  else
    status="FAIL"
    FAILED_COUNT=$((FAILED_COUNT + 1))
  fi

  end_ts="$(date +%s)"
  elapsed="$((end_ts - start_ts))s"

  STEP_NAMES+=("$name")
  STEP_STATUSES+=("$status")
  STEP_DURATIONS+=("$elapsed")

  if [[ "$status" == "PASS" ]]; then
    echo "[ OK ] ${name} (${elapsed})"
    return 0
  else
    echo "[FAIL] ${name} (${elapsed})" >&2
    return 1
  fi
}

run_python_unittest() {
  local pattern="$1"
  if [[ -z "$PYTHON_BIN" ]]; then
    echo "[FAIL] python3/python is required but not found in PATH." >&2
    return 1
  fi
  "$PYTHON_BIN" -m unittest discover -s tests/e2e -p "$pattern" -v
}

run_backend_unit() {
  go vet ./...
  local cmd=(go test -race -count=1)
  if [[ -n "$PARALLEL" ]]; then
    cmd+=(-p "$PARALLEL")
  fi
  if [[ "$COVERAGE" -eq 1 ]]; then
    cmd+=("-coverprofile=${REPORTS_DIR}/backend-coverage.out")
  fi
  cmd+=(./...)
  "${cmd[@]}"
}

run_agent_unit() {
  local cmd=(cargo test)
  if [[ -n "$PARALLEL" ]]; then
    cmd+=(-j "$PARALLEL")
  fi
  cmd+=(--manifest-path agent/Cargo.toml)
  "${cmd[@]}"
}

run_backend_integration() {
  go vet -tags=integration ./tests/integration/...
  local cmd=(go test -tags=integration -race -count=1 -v)
  if [[ -n "$PARALLEL" ]]; then
    cmd+=(-p "$PARALLEL")
  fi
  cmd+=(./tests/integration/...)
  "${cmd[@]}"
}

run_unit_layer() {
  if [[ "$COVERAGE" -eq 1 ]]; then
    mkdir -p "$REPORTS_DIR"
  fi

  run_step "deploy-config-guard" "$REPO_ROOT" \
    run_python_unittest "deploy_config_suite.py" || true

  run_step "backend-unit" "${REPO_ROOT}/backend" \
    run_backend_unit || true

  run_step "agent-unit" "$REPO_ROOT" \
    run_agent_unit || true

  run_step "frontend-typecheck" "${REPO_ROOT}/frontend" \
    pnpm typecheck || true

  if [[ "$COVERAGE" -eq 1 ]]; then
    run_step "frontend-unit" "${REPO_ROOT}/frontend" \
      pnpm test:coverage || true
  else
    run_step "frontend-unit" "${REPO_ROOT}/frontend" \
      pnpm test || true
  fi

  run_step "frontend-build" "${REPO_ROOT}/frontend" \
    pnpm build || true
}

run_integration_layer() {
  if ! run_step "docker-up-deps" "$REPO_ROOT" start_test_stack "deps" 0; then
    return 0
  fi

  INFOFLOW_TEST_DATABASE_URL="postgres://infoflow_test:infoflow_test_pw@127.0.0.1:${PG_PORT}/infoflow_test?sslmode=disable" \
  INFOFLOW_TEST_REDIS_URL="redis://:infoflow_test_redis_pw@127.0.0.1:${REDIS_PORT}/0" \
    run_step "backend-integration" "${REPO_ROOT}/backend" run_backend_integration || true
}

run_e2e_layer() {
  local build_flag=1
  if [[ "$SKIP_BUILD" -eq 1 ]]; then
    build_flag=0
  fi

  if ! run_step "docker-up-fullstack" "$REPO_ROOT" start_test_stack "fullstack" "$build_flag"; then
    return 0
  fi

  if ! run_step "e2e-api-security" "$REPO_ROOT" \
    bash -c 'export INFOFLOW_TEST_URL="$1" INFOFLOW_FRONTEND_URL="$2" INFOFLOW_REQUIRE_FRONTEND="1"; [[ -n "$3" ]] || { echo "[FAIL] python3/python not found in PATH." >&2; exit 1; }; exec "$3" -m unittest discover -s tests/e2e -p "api_security_suite.py" -v' \
      _ "http://127.0.0.1:${API_PORT}" "http://127.0.0.1:${WEB_PORT}" "$PYTHON_BIN"; then
    echo "[INFO] Dumping tail of backend-test logs for failure diagnosis:"
    docker compose -p "$PROJECT_NAME" -f "$COMPOSE_FILE" --profile fullstack logs --tail 80 backend-test || true
  fi
}

echo "[INFO] InfoFlow Unified Test Runner | Mode=${MODE} | Coverage=${COVERAGE} | Parallel=${PARALLEL:-auto} | Project=${PROJECT_NAME}"

case "$MODE" in
  unit)
    run_unit_layer
    ;;
  integration)
    run_integration_layer
    ;;
  e2e)
    run_e2e_layer
    ;;
  all)
    run_unit_layer
    run_integration_layer
    # Reset ephemeral Postgres/Redis before E2E so first-run /auth/setup starts on a pristine DB.
    stop_test_stack
    run_e2e_layer
    ;;
esac

TOTAL_END="$(date +%s)"
TOTAL_ELAPSED="$((TOTAL_END - TOTAL_START))s"

echo ""
echo "================================================================"
echo "                    TEST EXECUTION SUMMARY                      "
echo "================================================================"
printf "%-28s %-10s %10s\n" "STEP" "STATUS" "DURATION"
printf "%-28s %-10s %10s\n" "----------------------------" "----------" "----------"
for i in "${!STEP_NAMES[@]}"; do
  printf "%-28s %-10s %10s\n" "${STEP_NAMES[$i]}" "${STEP_STATUSES[$i]}" "${STEP_DURATIONS[$i]}"
done
printf "%-28s %-10s %10s\n" "----------------------------" "----------" "----------"
echo "Total steps: ${#STEP_NAMES[@]} | Failed: ${FAILED_COUNT} | Elapsed: ${TOTAL_ELAPSED}"

if [[ "$FAILED_COUNT" -gt 0 ]]; then
  exit 1
fi
exit 0
