import { useRef, useState, type FormEvent } from "react";
import { Navigate, useNavigate } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import { authQueryKeys, useAuth } from "../../hooks/useAuth";
import type { SystemStatus } from "../../types/api";
import { Button, Input, Spinner } from "../../components/ui";
import { PasswordStrengthIndicator } from "../../components/PasswordStrengthIndicator";
import {
  getFirstPasswordErrorKey,
  isStrongPassword,
  PASSWORD_MAX_LENGTH,
  PASSWORD_MIN_LENGTH,
} from "../../lib/passwordPolicy";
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

  const passwordErrorKey = getFirstPasswordErrorKey(password);
  const passwordValid = isStrongPassword(password);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    if (passwordErrorKey) {
      setError(
        t(`passwordPolicy.errors.${passwordErrorKey}`, {
          min: PASSWORD_MIN_LENGTH,
          max: PASSWORD_MAX_LENGTH,
        })
      );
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
      <AuthLayout title={t("setup.unavailableTitle")}>
        <Button type="button" variant="secondary" onClick={() => void refetchAuth()} className="w-full">
          {t("setup.retry")}
        </Button>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout title={t("setup.title")}>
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
        <div className="space-y-2">
          <Input
            id="setup-password"
            type="password"
            label={t("setup.passwordLabel")}
            placeholder={t("setup.passwordPlaceholder")}
            autoComplete="new-password"
            value={password}
            onChange={(e) => {
              setPassword(e.target.value);
              if (error) setError("");
            }}
            aria-describedby="setup-password-policy"
            required
            minLength={PASSWORD_MIN_LENGTH}
            maxLength={PASSWORD_MAX_LENGTH}
          />
          <PasswordStrengthIndicator id="setup-password-policy" password={password} />
        </div>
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

        <Button
          type="submit"
          variant="primary"
          size="lg"
          loading={submitting}
          disabled={!passwordValid}
          className="w-full"
        >
          {t("setup.submit")}
        </Button>
      </form>
    </AuthLayout>
  );
}
