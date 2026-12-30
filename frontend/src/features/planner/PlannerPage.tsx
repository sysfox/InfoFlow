import { useMemo, useState, type FormEvent } from "react";
import { useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { CalendarDays, ChevronLeft, ChevronRight, Plus, Trash2 } from "lucide-react";
import { Button, EmptyState, Input, Modal, Spinner, cn } from "../../components/ui";
import {
  createPlannerBlock,
  deletePlannerBlock,
  fetchPlannerBlocks,
  plannerKeys,
  usePlannerT,
} from "./api";
import { WorkloadPanel } from "./WorkloadPanel";

function startOfWeek(d: Date): Date {
  const copy = new Date(d);
  copy.setHours(0, 0, 0, 0);
  const day = copy.getDay();
  const diff = day === 0 ? -6 : 1 - day;
  copy.setDate(copy.getDate() + diff);
  return copy;
}

function toIsoDate(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

type Tab = "planner" | "workload";

export function PlannerPage() {
  const { wsId = "" } = useParams<{ wsId: string }>();
  const t = usePlannerT();
  const { i18n } = useTranslation("planner");
  const qc = useQueryClient();
  const [tab, setTab] = useState<Tab>("planner");
  const [weekStart, setWeekStart] = useState(() => startOfWeek(new Date()));
  const [open, setOpen] = useState(false);
  const [title, setTitle] = useState("");
  const [date, setDate] = useState(() => toIsoDate(new Date()));
  const [startTime, setStartTime] = useState("09:00");
  const [endTime, setEndTime] = useState("10:00");
  const [color, setColor] = useState("#2563eb");
  const [note, setNote] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const days = useMemo(() => {
    const formatter = new Intl.DateTimeFormat(i18n.language || "en", {
      weekday: "short",
      month: "numeric",
      day: "numeric",
    });
    return Array.from({ length: 7 }, (_, i) => {
      const d = new Date(weekStart);
      d.setDate(d.getDate() + i);
      return { date: d, key: toIsoDate(d), label: formatter.format(d) };
    });
  }, [weekStart, i18n.language]);

  const startIso = `${days[0].key}T00:00:00Z`;
  const endIso = `${days[6].key}T23:59:59Z`;
  const queryKey = plannerKeys.blocks(wsId, startIso, endIso);

  const { data: blocks = [], isLoading, isError, refetch } = useQuery({
    queryKey,
    queryFn: () => fetchPlannerBlocks(wsId, startIso, endIso),
    enabled: Boolean(wsId) && tab === "planner",
  });

  const createMut = useMutation({
    mutationFn: () =>
      createPlannerBlock(wsId, {
        title: title.trim(),
        start_at: new Date(`${date}T${startTime}:00`).toISOString(),
        end_at: new Date(`${date}T${endTime}:00`).toISOString(),
        color,
        note: note.trim(),
      }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
      setOpen(false);
      setTitle("");
      setNote("");
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => deletePlannerBlock(wsId, id),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!title.trim() || startTime >= endTime) return;
    createMut.mutate();
  };

  const shiftWeek = (delta: number) => {
    const next = new Date(weekStart);
    next.setDate(next.getDate() + delta * 7);
    setWeekStart(next);
  };

  return (
    <div className="mx-auto max-w-6xl space-y-5 p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <CalendarDays className="h-5 w-5 text-accent-primary" />
          <h1 className="text-lg font-semibold text-primary">{t("title")}</h1>
        </div>
        {tab === "planner" && (
          <div className="flex items-center gap-2">
            <Button size="sm" variant="ghost" onClick={() => shiftWeek(-1)} aria-label={t("blocks.prevWeek")}>
              <ChevronLeft className="h-4 w-4" />
            </Button>
            <Button size="sm" variant="secondary" onClick={() => setWeekStart(startOfWeek(new Date()))}>
              {t("blocks.today")}
            </Button>
            <Button size="sm" variant="ghost" onClick={() => shiftWeek(1)} aria-label={t("blocks.nextWeek")}>
              <ChevronRight className="h-4 w-4" />
            </Button>
            <Button size="sm" onClick={() => setOpen(true)}>
              <Plus className="h-4 w-4" />
              {t("blocks.new")}
            </Button>
          </div>
        )}
      </div>

      <div className="flex gap-1 border-b border-subtle">
        {(["planner", "workload"] as const).map((key) => (
          <button
            key={key}
            type="button"
            onClick={() => setTab(key)}
            className={cn(
              "border-b-2 px-3 py-2 text-sm font-medium transition-colors",
              tab === key
                ? "border-accent-primary text-primary"
                : "border-transparent text-secondary hover:text-primary"
            )}
          >
            {t(`tabs.${key}`)}
          </button>
        ))}
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {tab === "workload" ? (
        <WorkloadPanel workspaceId={wsId} />
      ) : isLoading ? (
        <div className="flex justify-center py-12">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<CalendarDays className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : (
        <div className="grid gap-3 md:grid-cols-7">
          {days.map((day) => {
            const dayBlocks = blocks
              .filter((b) => toIsoDate(new Date(b.start_at)) === day.key)
              .sort((a, b) => a.start_at.localeCompare(b.start_at));
            return (
              <div
                key={day.key}
                className="flex min-h-40 flex-col rounded-lg border border-subtle bg-surface-1 p-2.5 space-y-2"
              >
                <div className="flex items-center justify-between gap-1 text-xs font-medium text-secondary">
                  <span className="min-w-0 truncate">{day.label}</span>
                  <button
                    type="button"
                    onClick={() => {
                      setDate(day.key);
                      setOpen(true);
                    }}
                    className="shrink-0 rounded p-0.5 text-tertiary hover:text-primary"
                    aria-label={t("blocks.new")}
                  >
                    <Plus className="h-3.5 w-3.5" />
                  </button>
                </div>
                {dayBlocks.length === 0 ? (
                  <span className="text-xs text-tertiary">—</span>
                ) : (
                  dayBlocks.map((b) => (
                    <div
                      key={b.id}
                      className="rounded-md border border-subtle bg-layer-1 p-2 text-xs space-y-0.5"
                      style={{ borderLeftWidth: 3, borderLeftColor: b.color || "var(--bg-accent-primary)" }}
                    >
                      <div className="flex items-start justify-between gap-1">
                        <span className="font-medium text-primary">{b.title}</span>
                        <button
                          type="button"
                          onClick={() => deleteMut.mutate(b.id)}
                          className="shrink-0 text-tertiary hover:text-danger-primary"
                          aria-label={t("common:actions.delete")}
                        >
                          <Trash2 className="h-3 w-3" />
                        </button>
                      </div>
                      <div className="tabular-nums text-tertiary">
                        {new Date(b.start_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
                        {" – "}
                        {new Date(b.end_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
                      </div>
                    </div>
                  ))
                )}
              </div>
            );
          })}
        </div>
      )}

      <Modal open={open} onClose={() => setOpen(false)} title={t("blocks.new")}>
        <form onSubmit={handleSubmit} className="space-y-3">
          {errorMsg && (
            <div
              role="alert"
              className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
            >
              {errorMsg}
            </div>
          )}
          <div>
            <label htmlFor="planner-block-title" className="mb-1 block text-xs font-medium text-secondary">
              {t("blocks.title")}
            </label>
            <Input id="planner-block-title" value={title} onChange={(e) => setTitle(e.target.value)} required />
          </div>
          <div className="grid grid-cols-3 gap-2">
            <div>
              <label htmlFor="planner-block-date" className="mb-1 block text-xs font-medium text-secondary">
                {t("blocks.date")}
              </label>
              <Input id="planner-block-date" type="date" value={date} onChange={(e) => setDate(e.target.value)} required />
            </div>
            <div>
              <label htmlFor="planner-block-start" className="mb-1 block text-xs font-medium text-secondary">
                {t("blocks.start")}
              </label>
              <Input
                id="planner-block-start"
                type="time"
                value={startTime}
                onChange={(e) => setStartTime(e.target.value)}
                required
              />
            </div>
            <div>
              <label htmlFor="planner-block-end" className="mb-1 block text-xs font-medium text-secondary">
                {t("blocks.end")}
              </label>
              <Input
                id="planner-block-end"
                type="time"
                value={endTime}
                onChange={(e) => setEndTime(e.target.value)}
                required
              />
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label htmlFor="planner-block-color" className="mb-1 block text-xs font-medium text-secondary">
                {t("blocks.color")}
              </label>
              <Input
                id="planner-block-color"
                type="color"
                value={color}
                onChange={(e) => setColor(e.target.value)}
                className="h-9 p-1"
              />
            </div>
            <div>
              <label htmlFor="planner-block-note" className="mb-1 block text-xs font-medium text-secondary">
                {t("blocks.note")}
              </label>
              <Input id="planner-block-note" value={note} onChange={(e) => setNote(e.target.value)} />
            </div>
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setOpen(false)}>
              {t("common:actions.cancel")}
            </Button>
            <Button type="submit" disabled={createMut.isPending || !title.trim()}>
              {t("common:actions.create")}
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
