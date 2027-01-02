import { useMemo, useState } from "react";
import { useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { CalendarCheck, Check, Copy, Download, Plus, Trash2 } from "lucide-react";
import {
  Avatar,
  Badge,
  Button,
  EmptyState,
  Input,
  Modal,
  SkeletonRow,
  cn,
} from "../../components/ui";
import {
  checkinKeys,
  createCheckin,
  deleteCheckin,
  deleteCheckinResponse,
  fetchCheckinResponses,
  fetchCheckins,
  updateCheckin,
  upsertCheckinResponse,
  useCheckinsT,
} from "./api";
import type { CheckinDateGroup, CheckinMood } from "./types";

const MOODS: CheckinMood[] = ["", "great", "good", "okay", "blocked", "stressed"];

function moodVariant(mood: CheckinMood): "neutral" | "success" | "warning" | "danger" | "accent" {
  switch (mood) {
    case "great":
      return "success";
    case "good":
      return "accent";
    case "okay":
      return "neutral";
    case "blocked":
      return "danger";
    case "stressed":
      return "warning";
    default:
      return "neutral";
  }
}

function todayISO(): string {
  return new Date().toISOString().slice(0, 10);
}

function buildCheckinMarkdown(
  title: string,
  prompt: string,
  groups: CheckinDateGroup[],
  formatMood: (mood: CheckinMood) => string
): string {
  const lines: string[] = [`# ${title}`];
  if (prompt) lines.push("", prompt);
  for (const grp of groups) {
    lines.push("", `## ${grp.response_date}`);
    for (const resp of grp.responses) {
      const author = resp.author?.name ?? "Unknown";
      const moodTag = resp.mood ? ` (${formatMood(resp.mood)})` : "";
      lines.push("", `### ${author}${moodTag}`, "", resp.body);
    }
  }
  return lines.join("\n") + "\n";
}

function downloadMarkdownFile(filename: string, content: string): void {
  const blob = new Blob([content], { type: "text/markdown;charset=utf-8" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

export function CheckinsPage() {
  const { wsId } = useParams<{ wsId: string }>();
  const t = useCheckinsT();
  const { t: tCommon } = useTranslation("common");
  const queryClient = useQueryClient();

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [title, setTitle] = useState("");
  const [prompt, setPrompt] = useState("");
  const [scheduleCron, setScheduleCron] = useState("0 9 * * 1-5");

  const [responseDate, setResponseDate] = useState(todayISO);
  const [body, setBody] = useState("");
  const [mood, setMood] = useState<CheckinMood>("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [copiedSummary, setCopiedSummary] = useState(false);

  const checkinsQuery = useQuery({
    queryKey: checkinKeys.list(wsId ?? ""),
    queryFn: () => fetchCheckins(wsId!),
    enabled: Boolean(wsId),
  });

  const checkins = Array.isArray(checkinsQuery.data) ? checkinsQuery.data : [];
  const active = useMemo(
    () => checkins.find((c) => c.id === selectedId) ?? checkins[0] ?? null,
    [checkins, selectedId]
  );

  const responsesQuery = useQuery({
    queryKey: checkinKeys.responses(wsId ?? "", active?.id ?? ""),
    queryFn: () => fetchCheckinResponses(wsId!, active!.id),
    enabled: Boolean(wsId && active),
  });

  const invalidate = () => {
    if (wsId) void queryClient.invalidateQueries({ queryKey: checkinKeys.all(wsId) });
  };

  const createMut = useMutation({
    mutationFn: () =>
      createCheckin(wsId!, {
        title: title.trim(),
        prompt: prompt.trim(),
        schedule_cron: scheduleCron.trim(),
      }),
    onSuccess: (created) => {
      setErrorMsg(null);
      setCreateOpen(false);
      setTitle("");
      setPrompt("");
      setSelectedId(created.id);
      invalidate();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const toggleMut = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      updateCheckin(wsId!, id, { is_enabled: enabled }),
    onSuccess: () => invalidate(),
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => deleteCheckin(wsId!, id),
    onSuccess: () => {
      setSelectedId(null);
      invalidate();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const respondMut = useMutation({
    mutationFn: () =>
      upsertCheckinResponse(wsId!, active!.id, {
        response_date: responseDate,
        body: body.trim(),
        mood,
      }),
    onSuccess: () => {
      setErrorMsg(null);
      setBody("");
      invalidate();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteRespMut = useMutation({
    mutationFn: (respId: string) => deleteCheckinResponse(wsId!, active!.id, respId),
    onSuccess: () => invalidate(),
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  if (!wsId) return null;

  const groups = Array.isArray(responsesQuery.data) ? responsesQuery.data : [];

  return (
    <div className="flex h-full w-full overflow-hidden">
      <aside className="flex w-64 shrink-0 flex-col border-r border-subtle bg-surface-1">
        <div className="flex items-center justify-between border-b border-subtle px-3 py-2.5">
          <h1 className="text-14 font-semibold text-primary">{t("title")}</h1>
          <Button size="sm" variant="ghost" onClick={() => setCreateOpen(true)} aria-label={t("newCheckin")}>
            <Plus className="h-4 w-4" />
          </Button>
        </div>
        <div className="flex-1 overflow-y-auto p-2">
          {checkinsQuery.isLoading && !checkinsQuery.isFetched ? (
            <SkeletonRow />
          ) : checkinsQuery.isError ? (
            <div role="alert" className="px-2 py-4 text-center text-12 text-danger-primary">
              <p>{t("errors.loadFailed")}</p>
              <Button
                variant="ghost"
                size="xs"
                className="mt-1"
                onClick={() => void checkinsQuery.refetch()}
              >
                {tCommon("actions.retry")}
              </Button>
            </div>
          ) : checkins.length === 0 ? (
            <p className="px-2 py-4 text-center text-12 text-tertiary">{t("empty")}</p>
          ) : (
            <div className="space-y-1">
              {checkins.map((c) => (
                <button
                  key={c.id}
                  type="button"
                  onClick={() => setSelectedId(c.id)}
                  className={cn(
                    "flex w-full flex-col gap-0.5 rounded-md px-2.5 py-2 text-left transition-colors",
                    active?.id === c.id
                      ? "bg-accent-subtle text-accent-primary"
                      : "text-secondary hover:bg-layer-1 hover:text-primary"
                  )}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate text-13 font-medium">{c.title}</span>
                    <Badge variant={c.is_enabled ? "success" : "neutral"} size="sm">
                      {c.is_enabled ? t("enabled") : t("disabled")}
                    </Badge>
                  </div>
                  <span className="text-11 text-tertiary">
                    {t("responsesCount", { count: c.response_count })}
                  </span>
                </button>
              ))}
            </div>
          )}
        </div>
      </aside>

      <main className="flex min-w-0 flex-1 flex-col overflow-y-auto bg-canvas p-4 sm:p-6">
        {!active ? (
          <div className="flex flex-1 items-center justify-center">
            <EmptyState icon={<CalendarCheck className="h-6 w-6" />} title={t("selectCheckin")} />
          </div>
        ) : (
          <div className="mx-auto w-full max-w-3xl space-y-5">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div>
                <h2 className="text-18 font-semibold text-primary">{active.title}</h2>
                {active.prompt && <p className="mt-1 text-13 text-secondary">{active.prompt}</p>}
              </div>
              <div className="flex items-center gap-2">
                {groups.length > 0 && (
                  <>
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={t("copyMarkdown")}
                      onClick={() => {
                        const md = buildCheckinMarkdown(
                          active.title,
                          active.prompt,
                          groups,
                          (m) => t(`moods.${m === "" ? "none" : m}`)
                        );
                        void navigator.clipboard?.writeText(md).then(() => {
                          setCopiedSummary(true);
                          window.setTimeout(() => setCopiedSummary(false), 1500);
                        });
                      }}
                    >
                      {copiedSummary ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                      <span className="hidden sm:inline">
                        {copiedSummary ? t("copiedMarkdown") : t("copyMarkdown")}
                      </span>
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={t("exportMarkdown")}
                      onClick={() => {
                        const md = buildCheckinMarkdown(
                          active.title,
                          active.prompt,
                          groups,
                          (m) => t(`moods.${m === "" ? "none" : m}`)
                        );
                        const safe = active.title.replace(/[^\w\u4e00-\u9fa5.-]+/g, "_").slice(0, 60) || "checkin";
                        downloadMarkdownFile(`${safe}.md`, md);
                      }}
                    >
                      <Download className="h-3.5 w-3.5" />
                      <span className="hidden sm:inline">{t("exportMarkdown")}</span>
                    </Button>
                  </>
                )}
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => toggleMut.mutate({ id: active.id, enabled: !active.is_enabled })}
                >
                  {active.is_enabled ? t("disable") : t("enable")}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => deleteMut.mutate(active.id)}
                  aria-label={t("deleteCheckin")}
                >
                  <Trash2 className="h-4 w-4 text-danger-primary" />
                </Button>
              </div>
            </div>

            {errorMsg && (
              <div className="rounded-md border border-danger-primary/30 bg-danger-subtle px-3 py-1.5 text-12 text-danger-primary">
                {errorMsg}
              </div>
            )}

            <form
              onSubmit={(e) => {
                e.preventDefault();
                if (!body.trim()) return;
                respondMut.mutate();
              }}
              className="space-y-3 rounded-lg border border-subtle bg-surface-1 p-4"
            >
              <div className="flex flex-wrap items-center gap-3">
                <div className="flex items-center gap-2">
                  <label htmlFor="checkin-response-date" className="text-12 text-secondary">
                    {t("responseDate")}
                  </label>
                  <Input
                    id="checkin-response-date"
                    type="date"
                    value={responseDate}
                    onChange={(e) => setResponseDate(e.target.value)}
                    className="w-40"
                  />
                </div>
                <div className="flex flex-wrap items-center gap-1">
                  {MOODS.map((m) => (
                    <button
                      key={m || "none"}
                      type="button"
                      onClick={() => setMood(m)}
                      className={cn(
                        "inline-flex h-8 items-center rounded-full border px-3 text-12 whitespace-nowrap transition-colors",
                        mood === m
                          ? "border-accent-primary bg-accent-subtle text-accent-primary"
                          : "border-subtle bg-layer-1 text-secondary hover:bg-layer-2"
                      )}
                    >
                      {t(`moods.${m === "" ? "none" : m}`)}
                    </button>
                  ))}
                </div>
              </div>
              <textarea
                value={body}
                aria-label={t("responsePlaceholder")}
                onChange={(e) => setBody(e.target.value)}
                rows={3}
                placeholder={t("responsePlaceholder")}
                className="w-full rounded-md border border-subtle bg-canvas px-3 py-2 text-13 text-primary focus:outline-none focus:ring-1 focus:ring-accent-primary"
              />
              <div className="flex justify-end">
                <Button type="submit" disabled={!body.trim()} loading={respondMut.isPending}>
                  {t("submitResponse")}
                </Button>
              </div>
            </form>

            <div className="space-y-4">
              {responsesQuery.isLoading ? (
                <SkeletonRow />
              ) : responsesQuery.isError ? (
                <EmptyState
                  icon={<CalendarCheck className="h-5 w-5" />}
                  title={t("errors.loadFailed")}
                  action={
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => void responsesQuery.refetch()}
                    >
                      {tCommon("actions.retry")}
                    </Button>
                  }
                />
              ) : groups.length === 0 ? (
                <EmptyState icon={<CalendarCheck className="h-5 w-5" />} title={t("noResponses")} />
              ) : (
                groups.map((grp) => (
                  <section key={grp.response_date} className="space-y-2">
                    <h3 className="text-12 font-semibold uppercase tracking-wide text-tertiary">
                      {grp.response_date}
                    </h3>
                    <div className="space-y-2">
                      {grp.responses.map((resp) => (
                        <div
                          key={resp.id}
                          className="group flex items-start gap-3 rounded-lg border border-subtle bg-surface-1 p-3"
                        >
                          <Avatar
                            name={resp.author?.name ?? "?"}
                            color={resp.author?.avatar_color}
                            size="sm"
                          />
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-2">
                              <span className="text-13 font-medium text-primary">
                                {resp.author?.name ?? "Unknown"}
                              </span>
                              {resp.mood && (
                                <Badge variant={moodVariant(resp.mood)} size="sm">
                                  {t(`moods.${resp.mood}`)}
                                </Badge>
                              )}
                            </div>
                            <p className="mt-1 whitespace-pre-wrap text-13 text-secondary">
                              {resp.body}
                            </p>
                          </div>
                          <button
                            type="button"
                            aria-label={t("delete")}
                            onClick={() => deleteRespMut.mutate(resp.id)}
                            className="rounded p-1 text-tertiary opacity-0 transition-opacity hover:bg-danger-subtle hover:text-danger-primary group-hover:opacity-100"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      ))}
                    </div>
                  </section>
                ))
              )}
            </div>
          </div>
        )}
      </main>

      <Modal open={createOpen} onClose={() => setCreateOpen(false)} title={t("createCheckin")}>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!title.trim()) return;
            createMut.mutate();
          }}
          className="space-y-3"
        >
          <div className="space-y-1">
            <label htmlFor="checkin-title" className="text-12 font-medium text-secondary">
              {t("titleLabel")}
            </label>
            <Input
              id="checkin-title"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder={t("titlePlaceholder")}
              required
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="checkin-prompt" className="text-12 font-medium text-secondary">
              {t("promptLabel")}
            </label>
            <textarea
              id="checkin-prompt"
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              rows={2}
              placeholder={t("promptPlaceholder")}
              className="w-full rounded-md border border-subtle bg-canvas px-3 py-2 text-13 text-primary focus:outline-none focus:ring-1 focus:ring-accent-primary"
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="checkin-schedule" className="text-12 font-medium text-secondary">
              {t("scheduleLabel")}
            </label>
            <Input
              id="checkin-schedule"
              value={scheduleCron}
              onChange={(e) => setScheduleCron(e.target.value)}
              placeholder={t("schedulePlaceholder")}
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setCreateOpen(false)}>
              {t("cancel")}
            </Button>
            <Button type="submit" disabled={!title.trim()} loading={createMut.isPending}>
              {t("createCheckin")}
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
