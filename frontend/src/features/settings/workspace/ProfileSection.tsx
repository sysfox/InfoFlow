import { useEffect, useRef, useState, type ChangeEvent, type FormEvent } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { KeyRound, Save, Trash2, Upload } from "lucide-react";
import { api, ApiError, setBearerToken } from "../../../api/client";
import { authQueryKeys, useAuth } from "../../../hooks/useAuth";
import type { User } from "../../../types/api";
import { Avatar, Button, Input } from "../../../components/ui";
import { PasswordStrengthIndicator } from "../../../components/PasswordStrengthIndicator";
import {
  getFirstPasswordErrorKey,
  isStrongPassword,
  PASSWORD_MAX_LENGTH,
  PASSWORD_MIN_LENGTH,
} from "../../../lib/passwordPolicy";
import {
  ColorSwatchPicker,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import { AVATAR_COLOR_PALETTE } from "../constants";

const MAX_AVATAR_BYTES = 2 * 1024 * 1024;
const ALLOWED_AVATAR_MIMES = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
]);

export function ProfileSection() {
  const { t } = useTranslation(["settings", "auth"]);
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const fileInputRef = useRef<HTMLInputElement>(null);

  const [name, setName] = useState(user?.name ?? "");
  const [avatarColor, setAvatarColor] = useState(user?.avatar_color ?? AVATAR_COLOR_PALETTE[0]);
  const [avatarError, setAvatarError] = useState("");
  const [avatarSuccess, setAvatarSuccess] = useState("");
  const [profileError, setProfileError] = useState("");
  const [profileSuccess, setProfileSuccess] = useState("");

  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [pwError, setPwError] = useState("");
  const [pwSuccess, setPwSuccess] = useState("");

  useEffect(() => {
    if (user) {
      setName(user.name);
      setAvatarColor(user.avatar_color || AVATAR_COLOR_PALETTE[0]);
    }
  }, [user?.id, user?.name, user?.avatar_color]);

  const profileDirty =
    Boolean(user) &&
    (name.trim() !== user!.name ||
      avatarColor.toLowerCase() !== (user!.avatar_color || "").toLowerCase());

  const invalidateAvatarConsumers = () => {
    void queryClient.invalidateQueries({ queryKey: ["workspace-members"] });
    void queryClient.invalidateQueries({ queryKey: ["project-members"] });
    void queryClient.invalidateQueries({ queryKey: ["issues"] });
    void queryClient.invalidateQueries({ queryKey: ["modules"] });
    void queryClient.invalidateQueries({ queryKey: ["pages"] });
  };

  const uploadAvatarMutation = useMutation({
    mutationFn: (file: File) => {
      const formData = new FormData();
      formData.append("file", file);
      return api.upload<User>("/api/v1/auth/me/avatar", formData);
    },
    onSuccess: (updated) => {
      setAvatarError("");
      setAvatarSuccess(t("profile.avatarUploaded"));
      queryClient.setQueryData(authQueryKeys.me, updated);
      invalidateAvatarConsumers();
    },
    onError: (err) => {
      setAvatarSuccess("");
      if (err instanceof ApiError) {
        if (err.code === "CONTENT_MODERATION_REJECTED") {
          setAvatarError(t("profile.avatarModerationRejected"));
          return;
        }
        if (err.code === "MODERATION_UNAVAILABLE") {
          setAvatarError(t("profile.avatarModerationUnavailable"));
          return;
        }
        setAvatarError(err.message);
        return;
      }
      setAvatarError(t("profile.avatarUploadFailed"));
    },
  });

  const deleteAvatarMutation = useMutation({
    mutationFn: () => api.delete<{ data: User }>("/api/v1/auth/me/avatar"),
    onSuccess: (res) => {
      setAvatarError("");
      setAvatarSuccess(t("profile.avatarRemoved"));
      if (res && typeof res === "object" && "data" in res && res.data) {
        queryClient.setQueryData(authQueryKeys.me, res.data);
      } else {
        queryClient.setQueryData<User | null>(authQueryKeys.me, (prev) =>
          prev ? { ...prev, avatar_url: "" } : prev
        );
      }
      invalidateAvatarConsumers();
    },
    onError: (err) => {
      setAvatarSuccess("");
      setAvatarError(err instanceof ApiError ? err.message : t("profile.avatarRemoveFailed"));
    },
  });

  const handleAvatarSelected = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    setAvatarError("");
    setAvatarSuccess("");
    if (!ALLOWED_AVATAR_MIMES.has(file.type.toLowerCase())) {
      setAvatarError(t("profile.avatarTypeError"));
      return;
    }
    if (file.size > MAX_AVATAR_BYTES) {
      setAvatarError(t("profile.avatarSizeError"));
      return;
    }
    uploadAvatarMutation.mutate(file);
  };

  const updateProfileMutation = useMutation({
    mutationFn: (payload: { name: string; avatar_color: string }) =>
      api.patchData<User>("/api/v1/auth/me", payload),
    onSuccess: (updated) => {
      setProfileError("");
      setProfileSuccess(t("profile.updated"));
      queryClient.setQueryData(authQueryKeys.me, updated);
      void queryClient.invalidateQueries({ queryKey: ["workspace-members"] });
      void queryClient.invalidateQueries({ queryKey: ["project-members"] });
    },
    onError: (err) => {
      setProfileSuccess("");
      setProfileError(err instanceof ApiError ? err.message : t("profile.updateFailed"));
    },
  });

  const changePasswordMutation = useMutation({
    mutationFn: (payload: { current_password: string; new_password: string }) =>
      api.postData<{ message: string; token?: string }>("/api/v1/auth/password", payload),
    onSuccess: (res) => {
      if (res?.token) {
        setBearerToken(res.token);
      }
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
      setPwError("");
      setPwSuccess(t("profile.passwordChanged"));
    },
    onError: (err) => {
      setPwSuccess("");
      if (err instanceof ApiError && err.code === "INVALID_CURRENT_PASSWORD") {
        setPwError(t("profile.invalidCurrentPassword"));
        return;
      }
      setPwError(err instanceof ApiError ? err.message : t("profile.passwordUpdateFailed"));
    },
  });

  const handleProfileSubmit = (e: FormEvent) => {
    e.preventDefault();
    setProfileError("");
    setProfileSuccess("");
    const trimmed = name.trim();
    if (!trimmed || trimmed.length > 120) {
      setProfileError(t("profile.nameValidation"));
      return;
    }
    updateProfileMutation.mutate({
      name: trimmed,
      avatar_color: avatarColor.toLowerCase(),
    });
  };

  const newPasswordErrorKey = getFirstPasswordErrorKey(newPassword);
  const newPasswordValid = isStrongPassword(newPassword);
  const passwordsMatch = newPassword === confirmPassword;
  const canSubmitPassword = Boolean(currentPassword && newPasswordValid && passwordsMatch);

  const handlePasswordSubmit = (e: FormEvent) => {
    e.preventDefault();
    setPwError("");
    setPwSuccess("");
    if (!currentPassword) {
      setPwError(t("profile.currentPasswordRequired"));
      return;
    }
    if (newPasswordErrorKey) {
      setPwError(
        t(`auth:passwordPolicy.errors.${newPasswordErrorKey}`, {
          min: PASSWORD_MIN_LENGTH,
          max: PASSWORD_MAX_LENGTH,
        })
      );
      return;
    }
    if (!passwordsMatch) {
      setPwError(t("profile.passwordMismatch"));
      return;
    }
    changePasswordMutation.mutate({
      current_password: currentPassword,
      new_password: newPassword,
    });
  };

  return (
    <div className="space-y-6">
      <form onSubmit={handleProfileSubmit}>
        <SettingsCard
          title={t("profile.title")}
          footer={
            <>
              <span className="text-12 text-tertiary">{user?.email}</span>
              <div className="flex items-center gap-2">
                {profileDirty && user && (
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => {
                      setName(user.name);
                      setAvatarColor(user.avatar_color || AVATAR_COLOR_PALETTE[0]);
                      setProfileError("");
                      setProfileSuccess("");
                    }}
                  >
                    {t("common.reset")}
                  </Button>
                )}
                <Button
                  type="submit"
                  variant="primary"
                  size="sm"
                  loading={updateProfileMutation.isPending}
                  disabled={!profileDirty}
                >
                  <Save className="h-3.5 w-3.5" />
                  <span>{t("profile.saveButton")}</span>
                </Button>
              </div>
            </>
          }
        >
          <div className="space-y-5">
            <div className="flex flex-wrap items-center gap-4">
              <Avatar
                name={name || user?.name}
                color={avatarColor}
                src={user?.avatar_url}
                size="lg"
                className="h-12 w-12 text-16"
              />
              <div className="min-w-0 flex-1">
                <p className="truncate text-14 font-semibold text-primary">
                  {name || user?.name}
                </p>
                <p className="truncate text-12 text-tertiary">{user?.email}</p>
              </div>
              <div className="flex items-center gap-2">
                <input
                  ref={fileInputRef}
                  type="file"
                  accept="image/png,image/jpeg,image/webp,image/gif"
                  aria-label={t("profile.avatarUpload")}
                  className="sr-only"
                  onChange={handleAvatarSelected}
                />
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  loading={uploadAvatarMutation.isPending}
                  onClick={() => fileInputRef.current?.click()}
                >
                  <Upload className="h-3.5 w-3.5" />
                  <span>{t("profile.avatarUpload")}</span>
                </Button>
                {user?.avatar_url && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    loading={deleteAvatarMutation.isPending}
                    onClick={() => {
                      setAvatarError("");
                      setAvatarSuccess("");
                      deleteAvatarMutation.mutate();
                    }}
                    className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    <span>{t("profile.avatarRemove")}</span>
                  </Button>
                )}
              </div>
            </div>

            {avatarError && <SettingsNotice variant="danger">{avatarError}</SettingsNotice>}
            {avatarSuccess && <SettingsNotice variant="success">{avatarSuccess}</SettingsNotice>}

            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Input
                id="profile-name"
                label={t("profile.nameLabel")}
                value={name}
                maxLength={120}
                onChange={(e) => {
                  setName(e.target.value);
                  setProfileSuccess("");
                }}
                placeholder={t("profile.namePlaceholder")}
                required
              />
              <Input
                id="profile-email"
                label={t("profile.emailLabel")}
                value={user?.email ?? ""}
                disabled
              />
            </div>

            <ColorSwatchPicker
              label={t("profile.avatarColorLabel")}
              colors={AVATAR_COLOR_PALETTE}
              value={avatarColor}
              onChange={(color) => {
                setAvatarColor(color);
                setProfileSuccess("");
              }}
            />

            {profileError && <SettingsNotice variant="danger">{profileError}</SettingsNotice>}
            {profileSuccess && <SettingsNotice variant="success">{profileSuccess}</SettingsNotice>}
          </div>
        </SettingsCard>
      </form>

      <form onSubmit={handlePasswordSubmit}>
        <SettingsCard
          title={t("profile.passwordTitle")}
          footer={
            <div className="ml-auto">
              <Button
                type="submit"
                variant="primary"
                size="sm"
                loading={changePasswordMutation.isPending}
                disabled={!canSubmitPassword}
              >
                <KeyRound className="h-3.5 w-3.5" />
                <span>{t("profile.updatePasswordButton")}</span>
              </Button>
            </div>
          }
        >
          <div className="max-w-md space-y-4">
            <Input
              id="current-password"
              type="password"
              label={t("profile.currentPasswordLabel")}
              autoComplete="current-password"
              value={currentPassword}
              onChange={(e) => {
                setCurrentPassword(e.target.value);
                setPwSuccess("");
              }}
              required
            />
            <div className="space-y-2">
              <Input
                id="new-password"
                type="password"
                label={t("profile.newPasswordLabel")}
                autoComplete="new-password"
                placeholder={t("profile.newPasswordPlaceholder")}
                minLength={PASSWORD_MIN_LENGTH}
                maxLength={PASSWORD_MAX_LENGTH}
                aria-describedby="new-password-policy"
                value={newPassword}
                onChange={(e) => {
                  setNewPassword(e.target.value);
                  setPwError("");
                  setPwSuccess("");
                }}
                required
              />
              <PasswordStrengthIndicator id="new-password-policy" password={newPassword} />
            </div>
            <Input
              id="confirm-password"
              type="password"
              label={t("profile.confirmPasswordLabel")}
              autoComplete="new-password"
              placeholder={t("profile.confirmPasswordPlaceholder")}
              error={confirmPassword && !passwordsMatch ? t("profile.passwordMismatch") : undefined}
              value={confirmPassword}
              onChange={(e) => {
                setConfirmPassword(e.target.value);
                setPwError("");
                setPwSuccess("");
              }}
              required
            />

            {pwError && <SettingsNotice variant="danger">{pwError}</SettingsNotice>}
            {pwSuccess && <SettingsNotice variant="success">{pwSuccess}</SettingsNotice>}
          </div>
        </SettingsCard>
      </form>
    </div>
  );
}
