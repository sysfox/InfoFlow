import { useState, type FormEvent } from "react";
import { useParams } from "react-router-dom";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { CheckCircle2, Inbox } from "lucide-react";
import { Button, EmptyState, Input, Spinner } from "../../components/ui";
import {
  fetchPublicIntakeForm,
  intakeKeys,
  submitPublicIntakeForm,
  useIntakeT,
} from "./api";
import type { IntakePriority } from "./types";

const PRIORITIES: IntakePriority[] = ["urgent", "high", "medium", "low", "none"];

export function IntakePublicFormPage() {
  const { token } = useParams<{ token: string }>();
  const t = useIntakeT();
  const { t: tCommon } = useTranslation("common");

  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [priority, setPriority] = useState<IntakePriority>("medium");
  const [reporterName, setReporterName] = useState("");
  const [reporterEmail, setReporterEmail] = useState("");
  const [submitted, setSubmitted] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const formQuery = useQuery({
    queryKey: intakeKeys.publicForm(token ?? ""),
    queryFn: () => fetchPublicIntakeForm(token!),
    enabled: Boolean(token),
    retry: false,
  });

  const submitMutation = useMutation({
    mutationFn: () =>
      submitPublicIntakeForm(token!, {
        title: title.trim(),
        description: description.trim(),
        priority,
        reporter_name: reporterName.trim() || undefined,
        reporter_email: reporterEmail.trim() || undefined,
      }),
    onSuccess: () => {
      setSubmitted(true);
      setErrorMsg(null);
      setTitle("");
      setDescription("");
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!title.trim()) {
      setErrorMsg(t("errors.requiredTitle"));
      return;
    }
    submitMutation.mutate();
  };

  if (!token) return null;

  return (
    <div className="flex min-h-[100dvh] items-center justify-center bg-canvas px-4 py-10">
      <div className="w-full max-w-lg rounded-2xl border border-subtle bg-surface-1 p-6 shadow-overlay-100">
        {formQuery.isLoading ? (
          <div className="flex items-center justify-center py-12">
            <Spinner size="md" tone="muted" />
          </div>
        ) : formQuery.isError || !formQuery.data || formQuery.data.is_enabled === false ? (
          <EmptyState
            icon={<Inbox className="h-5 w-5" />}
            title={t("public.unavailable")}
          />
        ) : submitted ? (
          <div className="flex flex-col items-center gap-4 py-8 text-center">
            <CheckCircle2 className="h-10 w-10 text-success-primary" />
            <h1 className="text-18 font-semibold text-primary">{t("public.submitted")}</h1>
            <Button variant="secondary" size="sm" onClick={() => setSubmitted(false)}>
              {t("public.submitAnother")}
            </Button>
          </div>
        ) : (
          <form onSubmit={handleSubmit} className="flex flex-col gap-4">
            <div className="flex flex-col gap-1">
              <div className="flex items-center gap-2">
                <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-accent-primary text-11 font-bold text-on-color">
                  IF
                </div>
                <h1 className="text-18 font-semibold text-primary">{formQuery.data.name}</h1>
              </div>
              {formQuery.data.description && (
                <p className="text-13 text-secondary">{formQuery.data.description}</p>
              )}
            </div>

            {errorMsg && (
              <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
                {errorMsg}
              </div>
            )}

            <Input
              id="public-intake-title"
              label={t("fields.title")}
              placeholder={t("fields.titlePlaceholder")}
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              required
            />

            <div className="flex flex-col gap-1.5">
              <label
                htmlFor="public-intake-description"
                className="text-12 font-medium text-secondary"
              >
                {t("fields.description")}
              </label>
              <textarea
                id="public-intake-description"
                rows={4}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder={t("fields.descriptionPlaceholder")}
                className="w-full rounded-md border border-subtle bg-surface-1 px-3 py-2 text-13 text-primary placeholder:text-placeholder outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <label htmlFor="public-intake-priority" className="text-12 font-medium text-secondary">
                {t("fields.priority")}
              </label>
              <select
                id="public-intake-priority"
                value={priority}
                onChange={(e) => setPriority(e.target.value as IntakePriority)}
                className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong"
              >
                {PRIORITIES.map((p) => (
                  <option key={p} value={p}>
                    {tCommon(`priorities.${p}`)}
                  </option>
                ))}
              </select>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <Input
                id="public-intake-name"
                label={t("fields.reporterName")}
                value={reporterName}
                onChange={(e) => setReporterName(e.target.value)}
              />
              <Input
                id="public-intake-email"
                type="email"
                label={t("fields.reporterEmail")}
                value={reporterEmail}
                onChange={(e) => setReporterEmail(e.target.value)}
              />
            </div>

            <Button
              type="submit"
              variant="primary"
              size="md"
              className="mt-1 w-full"
              loading={submitMutation.isPending}
            >
              {t("public.submit")}
            </Button>
          </form>
        )}
      </div>
    </div>
  );
}
