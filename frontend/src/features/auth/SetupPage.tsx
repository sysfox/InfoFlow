import { useRef, useState, type FormEvent } from "react";
import { Navigate, useNavigate } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import { authQueryKeys, useAuth } from "../../hooks/useAuth";
import type { SystemStatus } from "../../types/api";
import { Button, Input, Spinner } from "../../components/ui";
import { AuthLayout } from "./AuthLayout";

export function SetupPage() {
  const { t } = useTranslation("auth");
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { status, statusLoading, statusError, isAuthenticated, refetchAuth, setup } = useAuth();
  const completedRef = useRef(false);

  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [workspaceName, setWorkspaceName] = useState("My Workspace");
  const [workspaceSlug, setWorkspaceSlug] = useState("my-workspace");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    if (password.length < 8) {
      setError(t("setup.passwordMinLength"));
      return;
    }
    setSubmitting(true);
    try {
      const auth = await setup({
        name: name.trim(),
        email: email.trim(),
        password,
        workspace_name: workspaceName.trim() || undefined,
        workspace_slug: workspaceSlug.trim() || undefined,
      });
      completedRef.current = true;
      if (auth.workspace?.id) {
        navigate(`/w/${auth.workspace.id}`, { replace: true });
      } else {
        navigate("/", { replace: true });
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === "ALREADY_INITIALIZED") {
        queryClient.setQueryData<SystemStatus>(authQueryKeys.status, (prev) =>
          prev
            ? { ...prev, initialized: true }
            : { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false }
        );
        void queryClient.invalidateQueries({ queryKey: authQueryKeys.status });
        completedRef.current = true;
        navigate(isAuthenticated ? "/" : "/login", { replace: true });
        return;
      }
      setError(err instanceof ApiError ? err.message : t("setup.failed"));
    } finally {
      setSubmitting(false);
    }
  };

  if (!submitting && !completedRef.current && status?.initialized) {
    return <Navigate to={isAuthenticated ? "/" : "/login"} replace />;
  }

  if (!submitting && !completedRef.current && statusLoading) {
    return (
      <AuthLayout title={t("setup.checkingTitle")}>
        <div className="flex justify-center py-8">
          <Spinner size="lg" label={t("setup.checkingTitle")} />
        </div>
      </AuthLayout>
    );
  }

  if (!submitting && !completedRef.current && (statusError || !status)) {
    return (
      <AuthLayout
        title={t("setup.unavailableTitle")}
        subtitle={t("setup.unavailableSubtitle")}
      >
        <Button type="button" variant="secondary" onClick={() => void refetchAuth()} className="w-full">
          {t("setup.retry")}
        </Button>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout
      title={t("setup.title")}
      subtitle={t("setup.subtitle")}
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        <Input
          id="setup-name"
          label={t("setup.nameLabel")}
          placeholder={t("setup.namePlaceholder")}
          value={name}
          onChange={(e) => setName(e.target.value)}
          required
          autoFocus
        />
        <Input
          id="setup-email"
          type="email"
          label={t("setup.emailLabel")}
          placeholder={t("setup.emailPlaceholder")}
          autoComplete="email"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          required
        />
        <Input
          id="setup-password"
          type="password"
          label={t("setup.passwordLabel")}
          placeholder={t("setup.passwordPlaceholder")}
          autoComplete="new-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          required
          minLength={8}
        />
        <div className="pt-2 border-t border-subtle space-y-3">
          <Input
            id="setup-ws-name"
            label={t("setup.workspaceNameLabel")}
            placeholder={t("setup.workspaceNamePlaceholder")}
            value={workspaceName}
            onChange={(e) => {
              const val = e.target.value;
              setWorkspaceName(val);
              setWorkspaceSlug(
                val
                  .toLowerCase()
                  .replace(/[^a-z0-9]+/g, "-")
                  .replace(/^-+|-+$/g, "")
                  .slice(0, 40)
              );
            }}
          />
          <Input
            id="setup-ws-slug"
            label={t("setup.workspaceSlugLabel")}
            placeholder={t("setup.workspaceSlugPlaceholder")}
            value={workspaceSlug}
            onChange={(e) =>
              setWorkspaceSlug(
                e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "")
              )
            }
          />
        </div>

        {error && (
          <div className="rounded-md bg-danger-subtle border border-danger-subtle px-3 py-2 text-12 text-danger-primary">
            {error}
          </div>
        )}

        <Button type="submit" variant="primary" size="lg" loading={submitting} className="w-full">
          {t("setup.submit")}
        </Button>
      </form>
    </AuthLayout>
  );
}
