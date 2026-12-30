import { useRef, useState, type FormEvent, type PointerEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Trash2, TrendingUp } from "lucide-react";
import { Button, EmptyState, Input, Modal, Spinner } from "../../components/ui";
import {
  createHillChartDot,
  deleteHillChartDot,
  fetchHillChartDots,
  planningKeys,
  updateHillChartDot,
  usePlanningT,
} from "./api";
import type { HillChartDot } from "./types";

export interface HillChartPanelProps {
  workspaceId: string;
  projectId: string;
  canWrite?: boolean;
}

const CHART_W = 600;
const CHART_H = 180;
const PAD_X = 28;
const BASE_Y = 148;
const AMP = 110;

function pctToX(pct: number): number {
  return PAD_X + (Math.max(0, Math.min(100, pct)) / 100) * (CHART_W - PAD_X * 2);
}

function pctToY(pct: number): number {
  const rad = ((Math.max(0, Math.min(100, pct)) / 100) * Math.PI * 2) - Math.PI;
  const norm = (Math.cos(rad) + 1) / 2;
  return BASE_Y - norm * AMP;
}

function buildHillPath(): string {
  const pts: string[] = [];
  for (let i = 0; i <= 100; i += 2) {
    const cmd = i === 0 ? "M" : "L";
    pts.push(`${cmd}${pctToX(i).toFixed(1)},${pctToY(i).toFixed(1)}`);
  }
  return pts.join(" ");
}

const HILL_PATH = buildHillPath();

export function HillChartPanel({
  workspaceId,
  projectId,
  canWrite = true,
}: HillChartPanelProps) {
  const t = usePlanningT();
  const qc = useQueryClient();
  const svgRef = useRef<SVGSVGElement | null>(null);
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [dragPct, setDragPct] = useState<number | null>(null);
  const [open, setOpen] = useState(false);
  const [label, setLabel] = useState("");
  const [color, setColor] = useState("#2563eb");
  const [note, setNote] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const queryKey = planningKeys.hillChart(workspaceId, projectId);
  const { data: dots = [], isLoading, isError, refetch } = useQuery({
    queryKey,
    queryFn: () => fetchHillChartDots(workspaceId, projectId),
    enabled: Boolean(workspaceId && projectId),
  });

  const createMut = useMutation({
    mutationFn: () =>
      createHillChartDot(workspaceId, projectId, {
        label: label.trim(),
        color,
        position_pct: 15,
        note: note.trim(),
      }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
      setOpen(false);
      setLabel("");
      setNote("");
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const moveMut = useMutation({
    mutationFn: ({ id, position_pct }: { id: string; position_pct: number }) =>
      updateHillChartDot(workspaceId, projectId, id, { position_pct }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => deleteHillChartDot(workspaceId, projectId, id),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const clientXToPct = (clientX: number): number => {
    const svg = svgRef.current;
    if (!svg) return 0;
    const rect = svg.getBoundingClientRect();
    const x = ((clientX - rect.left) / rect.width) * CHART_W;
    return Math.round(
      Math.max(0, Math.min(100, ((x - PAD_X) / (CHART_W - PAD_X * 2)) * 100))
    );
  };

  const handlePointerDown = (e: PointerEvent<SVGCircleElement>, dot: HillChartDot) => {
    if (!canWrite) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    setDraggingId(dot.id);
    setDragPct(dot.position_pct);
  };

  const handlePointerMove = (e: PointerEvent<SVGCircleElement>) => {
    if (!draggingId) return;
    setDragPct(clientXToPct(e.clientX));
  };

  const handlePointerUp = () => {
    if (draggingId && dragPct !== null) {
      moveMut.mutate({ id: draggingId, position_pct: dragPct });
    }
    setDraggingId(null);
    setDragPct(null);
  };

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    if (!label.trim()) return;
    createMut.mutate();
  };

  return (
    <section className="rounded-lg border border-subtle bg-surface-1 p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <TrendingUp className="h-4 w-4 text-tertiary" />
          <h3 className="text-sm font-semibold text-primary">{t("hillChart.title")}</h3>
        </div>
        {canWrite && (
          <Button size="sm" variant="secondary" onClick={() => setOpen(true)}>
            <Plus className="h-3.5 w-3.5" />
            {t("hillChart.addDot")}
          </Button>
        )}
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="mb-3 rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {isLoading ? (
        <div className="flex justify-center py-6">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<TrendingUp className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : (
        <div className="space-y-3">
          <svg
            ref={svgRef}
            viewBox={`0 0 ${CHART_W} ${CHART_H}`}
            className="w-full select-none overflow-visible"
          >
            <line
              x1={CHART_W / 2}
              y1={24}
              x2={CHART_W / 2}
              y2={BASE_Y}
              stroke="var(--border-subtle)"
              strokeDasharray="4 4"
            />
            <line
              x1={PAD_X}
              y1={BASE_Y}
              x2={CHART_W - PAD_X}
              y2={BASE_Y}
              stroke="var(--border-strong)"
            />
            <path d={HILL_PATH} fill="none" stroke="var(--border-strong)" strokeWidth={2} />
            <text
              x={CHART_W * 0.25}
              y={168}
              textAnchor="middle"
              fill="var(--txt-tertiary)"
              fontSize={11}
            >
              {t("hillChart.figuringOut")}
            </text>
            <text
              x={CHART_W * 0.75}
              y={168}
              textAnchor="middle"
              fill="var(--txt-tertiary)"
              fontSize={11}
            >
              {t("hillChart.makingItHappen")}
            </text>

            {dots.map((dot) => {
              const pct = draggingId === dot.id && dragPct !== null ? dragPct : dot.position_pct;
              const cx = pctToX(pct);
              const cy = pctToY(pct);
              return (
                <g key={dot.id}>
                  <circle
                    cx={cx}
                    cy={cy}
                    r={9}
                    fill={dot.color || "var(--bg-accent-primary)"}
                    stroke="var(--bg-surface-1)"
                    strokeWidth={2}
                    className={canWrite ? "cursor-grab active:cursor-grabbing" : undefined}
                    onPointerDown={(e) => handlePointerDown(e, dot)}
                    onPointerMove={handlePointerMove}
                    onPointerUp={handlePointerUp}
                  >
                    <title>{`${dot.label} (${pct}%)`}</title>
                  </circle>
                  <text
                    x={cx}
                    y={cy - 14}
                    textAnchor="middle"
                    fill="var(--txt-primary)"
                    fontSize={11}
                  >
                    {dot.label}
                  </text>
                </g>
              );
            })}
          </svg>

          {dots.length === 0 ? (
            <EmptyState icon={<TrendingUp className="h-5 w-5" />} title={t("hillChart.empty")} />
          ) : (
            <ul className="divide-y divide-subtle border-t border-subtle">
              {dots.map((dot) => (
                <li key={dot.id} className="flex items-center justify-between gap-2 py-2 text-xs">
                  <div className="flex min-w-0 items-center gap-2">
                    <span
                      className="h-2.5 w-2.5 shrink-0 rounded-full"
                      style={{ backgroundColor: dot.color }}
                    />
                    <span className="truncate font-medium text-primary">{dot.label}</span>
                    {dot.note && <span className="truncate text-tertiary">{dot.note}</span>}
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <span className="tabular-nums text-secondary">{dot.position_pct}%</span>
                    {canWrite && (
                      <button
                        type="button"
                        onClick={() => deleteMut.mutate(dot.id)}
                        className="text-tertiary hover:text-danger-primary"
                        aria-label={t("common:actions.delete")}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      <Modal open={open} onClose={() => setOpen(false)} title={t("hillChart.addDot")}>
        <form onSubmit={handleCreate} className="space-y-3">
          {errorMsg && (
            <div
              role="alert"
              className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
            >
              {errorMsg}
            </div>
          )}
          <div>
            <label htmlFor="hill-dot-label" className="mb-1 block text-xs font-medium text-secondary">
              {t("hillChart.label")}
            </label>
            <Input id="hill-dot-label" value={label} onChange={(e) => setLabel(e.target.value)} required />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label htmlFor="hill-dot-color" className="mb-1 block text-xs font-medium text-secondary">
                {t("hillChart.color")}
              </label>
              <Input
                id="hill-dot-color"
                type="color"
                value={color}
                onChange={(e) => setColor(e.target.value)}
                className="h-9 p-1"
              />
            </div>
            <div>
              <label htmlFor="hill-dot-note" className="mb-1 block text-xs font-medium text-secondary">
                {t("hillChart.note")}
              </label>
              <Input id="hill-dot-note" value={note} onChange={(e) => setNote(e.target.value)} />
            </div>
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setOpen(false)}>
              {t("common:actions.cancel")}
            </Button>
            <Button type="submit" disabled={createMut.isPending || !label.trim()}>
              {t("common:actions.create")}
            </Button>
          </div>
        </form>
      </Modal>
    </section>
  );
}
