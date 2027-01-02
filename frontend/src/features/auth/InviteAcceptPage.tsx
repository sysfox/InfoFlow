import { useRef, useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate, useParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Eye, EyeOff } from "lucide-react";
import { api, ApiError } from "../../api/client";
import { authQueryKeys, useAuth } from "../../hooks/useAuth";
import type { AcceptInviteResponse, InvitePreview } from "../../types/api";
import { Badge, Button, Input, Spinner } from "../../components/ui";
import { PasswordStrengthIndicator } from "../../components/PasswordStrengthIndicator";
import {
  getFirstPasswordErrorKey,
  isStrongPassword,
  PASSWORD_MAX_LENGTH,
  PASSWORD_MIN_LENGTH,
} from "../../lib/passwordPolicy";
import { AuthLayout } from "./AuthLayout";

export function InviteAcceptPage() {
  const { t } = useTranslation("auth");
  const { token } = useParams<{ token: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { user, isAuthenticated, status, setSessionUser } = useAuth();

  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const acceptedRef = useRef(false);

  const previewQuery = useQuery({
    queryKey: ["invite-preview", token],
    queryFn: () => api.getData<InvitePreview>(`/api/v1/invites/${encodeURIComponent(token || "")}`),
    enabled: Boolean(token) && !acceptedRef.current,
    retry: false,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  });

  const invite = previewQuery.data;

  const formatInviteActionError = (err: unknown, fallbackKey: "invite.acceptFailed" | "invite.signupAcceptFailed") => {
    if (err instanceof ApiError && (err.status === 429 || err.code === "RATE_LIMITED")) {
      return t("invite.rateLimitedError");
    }
    return err instanceof ApiError ? err.message : t(fallbackKey);
  };

  const getRoleLabel = (role: string) => {
    switch (role) {
      case "owner":
      case "admin":
      case "member":
      case "guest":
        return t(`invite.roles.${role}`);
      default:
        return role;
    }
  };

  const handleAcceptAuthenticated = async () => {
    if (!token) return;
    setError("");
    setSubmitting(true);
    try {
      const res = await api.postData<AcceptInviteResponse>(
        `/api/v1/invites/${encodeURIComponent(token)}/accept`,
        {}
      );
      acceptedRef.current = true;
      queryClient.removeQueries({ queryKey: ["invite-preview", token] });
      await queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      navigate(res?.workspace_id ? `/w/${res.workspace_id}` : "/", { replace: true });
    } catch (err) {
      setError(formatInviteActionError(err, "invite.acceptFailed"));
    } finally {
      setSubmitting(false);
    }
  };

  const passwordErrorKey = getFirstPasswordErrorKey(password);
  const passwordValid = isStrongPassword(password);

  const handleSignupAndAccept = async (e: FormEvent) => {
    e.preventDefault();
    if (!token) return;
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
      const res = await api.postData<AcceptInviteResponse>(
        `/api/v1/invites/${encodeURIComponent(token)}/accept`,
        {
          name: name.trim(),
          email: email.trim(),
          password,
        }
      );
      if (res?.user) {
        setSessionUser({
          user: {
            ...res.user,
            is_active: true,
            created_at: "",
            updated_at: "",
          },
          token: res.token,
        });
        await queryClient.invalidateQueries({ queryKey: authQueryKeys.me });
      }
      acceptedRef.current = true;
      queryClient.removeQueries({ queryKey: ["invite-preview", token] });
      await queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      navigate(res?.workspace_id ? `/w/${res.workspace_id}` : "/", { replace: true });
    } catch (err) {
      setError(formatInviteActionError(err, "invite.signupAcceptFailed"));
    } finally {
      setSubmitting(false);
    }
  };

  if (status && !status.initialized) {
    return <Navigate to="/setup" replace />;
  }

  if (previewQuery.isLoading) {
    return (
      <AuthLayout title={t("invite.loadingTitle")}>
        <div className="flex justify-center py-8">
          <Spinner size="lg" />
        </div>
      </AuthLayout>
    );
  }

  if (previewQuery.isError || !invite) {
    const err = previewQuery.error;
    const isRateLimited =
      err instanceof ApiError && (err.status === 429 || err.code === "RATE_LIMITED");
    const msgLower = err instanceof ApiError ? err.message.toLowerCase() : "";
    const codeUpper = err instanceof ApiError ? err.code.toUpperCase() : "";
    const isRevoked = codeUpper === "INVITE_REVOKED" || msgLower.includes("revoked");
    const isExpired = codeUpper === "INVITE_EXPIRED" || msgLower.includes("expired");
    const isExhausted =
      err instanceof ApiError &&
      (codeUpper === "INVITE_EXHAUSTED" ||
        msgLower.includes("exhausted") ||
        msgLower.includes("max uses") ||
        err.status === 410);
    const isInvalid =
      codeUpper === "NOT_FOUND" ||
      codeUpper === "INVALID_INVITE" ||
      (err instanceof ApiError && err.status === 404);

    let title = t("invite.unavailableTitle");
    if (isRateLimited) title = t("invite.rateLimitedTitle");
    else if (isRevoked) title = t("invite.revokedTitle");
    else if (isExpired) title = t("invite.expiredTitle");
    else if (isExhausted) title = t("invite.exhaustedTitle");
    else if (isInvalid) title = t("invite.invalidTitle");

    return (
      <AuthLayout
        title={title}
        footer={
          <Link to="/login" className="text-link-primary font-medium hover:underline">
            {t("invite.goToSignIn")}
          </Link>
        }
      >
        {isRateLimited && (
          <div className="space-y-4">
            <p className="text-13 text-secondary">{t("invite.rateLimitedMessage")}</p>
            <Button
              variant="secondary"
              size="lg"
              onClick={() => void previewQuery.refetch()}
              className="w-full"
            >
              {t("invite.retry")}
            </Button>
          </div>
        )}
      </AuthLayout>
    );
  }

  return (
    <AuthLayout
      title={t("invite.joinTitle", { workspace: invite.workspace_name })}
      footer={
        !isAuthenticated ? (
          <span>
            {t("invite.alreadyHave")}
            <Link
              to="/login"
              state={{ from: `/invite/${token}` }}
              className="ml-1 text-link-primary font-medium hover:underline"
            >
              {t("invite.signInFirst")}
            </Link>
          </span>
        ) : undefined
      }
    >
      <div className="mb-5 rounded-lg bg-layer-1 border border-subtle px-3.5 py-2.5 space-y-2">
        <div className="flex items-center justify-between gap-2">
          <div className="min-w-0">
            <p className="text-13 font-medium text-primary truncate">{invite.workspace_name}</p>
            <p className="text-11 text-tertiary font-code truncate">/{invite.workspace_slug}</p>
          </div>
          <Badge variant="accent" size="md">
            {getRoleLabel(invite.role)}
          </Badge>
        </div>
        {(invite.inviter_name || invite.project_name || invite.expires_at) && (
          <div className="flex flex-wrap gap-x-3 gap-y-1 border-t border-subtle/70 pt-2 text-11 text-secondary">
            {invite.inviter_name && (
              <span>{t("invite.invitedBy", { name: invite.inviter_name })}</span>
            )}
            {invite.project_name && (
              <span>
                {t("invite.targetProject", { name: invite.project_name })}
                {invite.project_role ? ` (${invite.project_role})` : ""}
              </span>
            )}
            {invite.expires_at && !Number.isNaN(Date.parse(invite.expires_at)) && (
              <span className="tabular-nums">
                {t("invite.expiresAt", {
                  date: new Date(invite.expires_at).toLocaleDateString(),
                })}
              </span>
            )}
          </div>
        )}
      </div>

      {invite.email_required && (
        <div className="mb-4 rounded-md bg-layer-1 border border-subtle px-3 py-2 text-12 text-secondary">
          {t("invite.restrictedPrefix")}{" "}
          <span className="font-medium font-code text-primary">
            {invite.email_hint || t("invite.specificEmailFallback")}
          </span>
          .
        </div>
      )}

      {isAuthenticated ? (
        <div className="space-y-4">
          <p className="text-13 text-secondary">
            {t("invite.signedInAsPrefix")} <span className="font-medium text-primary">{user?.email}</span>.
          </p>
          {error && (
            <div className="rounded-md bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
              {error}
            </div>
          )}
          <Button
            variant="primary"
            size="lg"
            loading={submitting}
            onClick={() => void handleAcceptAuthenticated()}
            className="w-full"
          >
            {t("invite.acceptButton")}
          </Button>
        </div>
      ) : (
        <form onSubmit={handleSignupAndAccept} className="space-y-4">
          <Input
            id="invite-name"
            label={t("invite.nameLabel")}
            placeholder={t("invite.namePlaceholder")}
            value={name}
            onChange={(e) => setName(e.target.value)}
            required
            autoFocus
          />
          <Input
            id="invite-email"
            type="email"
            label={t("invite.emailLabel")}
            placeholder={invite.email_hint || t("invite.emailPlaceholder")}
            hint={
              invite.email_required && invite.email_hint
                ? t("invite.emailHint", { hint: invite.email_hint })
                : undefined
            }
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            required
          />
          <div className="space-y-2">
            <div className="relative">
              <Input
                id="invite-password"
                type={showPassword ? "text" : "password"}
                label={t("invite.passwordLabel")}
                placeholder={t("invite.passwordPlaceholder")}
                autoComplete="new-password"
                value={password}
                onChange={(e) => {
                  setPassword(e.target.value);
                  if (error) setError("");
                }}
                aria-describedby="invite-password-policy"
                className="pr-9"
                required
                minLength={PASSWORD_MIN_LENGTH}
                maxLength={PASSWORD_MAX_LENGTH}
              />
              <button
                type="button"
                onClick={() => setShowPassword((prev) => !prev)}
                aria-label={t(showPassword ? "invite.hidePassword" : "invite.showPassword")}
                className="absolute right-2.5 bottom-2 text-tertiary hover:text-primary transition-colors"
              >
                {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
            <PasswordStrengthIndicator id="invite-password-policy" password={password} />
          </div>
          <p className="text-11 text-tertiary">{t("invite.privacyNote")}</p>
          {error && (
            <div className="rounded-md bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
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
            {t("invite.createAndJoin")}
          </Button>
        </form>
      )}
    </AuthLayout>
  );
}
