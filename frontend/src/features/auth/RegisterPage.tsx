import { useRef, useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import { authQueryKeys, useAuth } from "../../hooks/useAuth";
import { Button, Input, Spinner } from "../../components/ui";
import { AuthLayout } from "./AuthLayout";

export function RegisterPage() {
  const { t } = useTranslation("auth");
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { register, status, statusLoading, statusError, isAuthenticated, refetchAuth } = useAuth();
  const completedRef = useRef(false);

  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    if (password.length < 8) {
      setError(t("register.passwordMinLength"));
      return;
    }
    setSubmitting(true);
    try {
      await register({ name: name.trim(), email: email.trim(), password });
      completedRef.current = true;
      navigate("/", { replace: true });
    } catch (err) {
      if (err instanceof ApiError && err.code === "NOT_INITIALIZED") {
        void queryClient.invalidateQueries({ queryKey: authQueryKeys.status });
        completedRef.current = true;
        navigate("/setup", { replace: true });
        return;
      }
      if (err instanceof ApiError && err.code === "REGISTRATION_DISABLED") {
        void queryClient.invalidateQueries({ queryKey: authQueryKeys.status });
      }
      setError(err instanceof ApiError ? err.message : t("register.failed"));
    } finally {
      setSubmitting(false);
    }
  };

  if (!submitting && !completedRef.current && statusLoading) {
    return (
      <AuthLayout title={t("register.checkingTitle")}>
        <div className="flex justify-center py-8">
          <Spinner size="lg" label={t("register.checkingTitle")} />
        </div>
      </AuthLayout>
    );
  }

  if (!submitting && !completedRef.current && (statusError || !status)) {
    return (
      <AuthLayout
        title={t("register.unavailableTitle")}
        subtitle={t("register.unavailableSubtitle")}
        footer={
          <Link to="/login" className="text-link-primary font-medium hover:underline">
            {t("register.backToSignIn")}
          </Link>
        }
      >
        <Button type="button" variant="secondary" onClick={() => void refetchAuth()} className="w-full">
          {t("register.retry")}
        </Button>
      </AuthLayout>
    );
  }

  if (!submitting && !completedRef.current && status && !status.initialized) {
    return <Navigate to="/setup" replace />;
  }

  if (!submitting && !completedRef.current && isAuthenticated) {
    return <Navigate to="/" replace />;
  }

  if (!submitting && !completedRef.current && status && !status.registration_open) {
    return (
      <AuthLayout
        title={t("register.disabledTitle")}
        subtitle={t("register.disabledSubtitle")}
        footer={
          <Link to="/login" className="text-link-primary font-medium hover:underline">
            {t("register.backToSignIn")}
          </Link>
        }
      >
        <p className="text-13 text-secondary">
          {t("register.disabledBody")}
        </p>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout
      title={t("register.title")}
      subtitle={t("register.subtitle")}
      footer={
        <span>
          {t("register.alreadyHave")}{" "}
          <Link to="/login" className="text-link-primary font-medium hover:underline">
            {t("register.signInLink")}
          </Link>
        </span>
      }
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        <Input
          id="register-name"
          label={t("register.nameLabel")}
          placeholder={t("register.namePlaceholder")}
          value={name}
          onChange={(e) => setName(e.target.value)}
          required
          autoFocus
        />
        <Input
          id="register-email"
          type="email"
          label={t("register.emailLabel")}
          placeholder={t("register.emailPlaceholder")}
          autoComplete="email"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          required
        />
        <Input
          id="register-password"
          type="password"
          label={t("register.passwordLabel")}
          placeholder={t("register.passwordPlaceholder")}
          autoComplete="new-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          required
          minLength={8}
        />

        {error && (
          <div className="rounded-md bg-danger-subtle border border-danger-subtle px-3 py-2 text-12 text-danger-primary">
            {error}
          </div>
        )}

        <Button type="submit" variant="primary" size="lg" loading={submitting} className="w-full">
          {t("register.submit")}
        </Button>
      </form>
    </AuthLayout>
  );
}
