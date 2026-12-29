import { useEffect, useState, type FormEvent } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { KeyRound, Save } from "lucide-react";
import { api, ApiError, setBearerToken } from "../../../api/client";
import { authQueryKeys, useAuth } from "../../../hooks/useAuth";
import type { User } from "../../../types/api";
import { Avatar, Button, Input } from "../../../components/ui";
import {
  ColorSwatchPicker,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import { AVATAR_COLOR_PALETTE } from "../constants";

export function ProfileSection() {
  const { t } = useTranslation("settings");
  const { user } = useAuth();
  const queryClient = useQueryClient();

  const [name, setName] = useState(user?.name ?? "");
  const [avatarColor, setAvatarColor] = useState(user?.avatar_color ?? AVATAR_COLOR_PALETTE[0]);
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

  const handlePasswordSubmit = (e: FormEvent) => {
    e.preventDefault();
    setPwError("");
    setPwSuccess("");
    if (!currentPassword) {
      setPwError(t("profile.currentPasswordRequired"));
      return;
    }
    if (newPassword.length < 8) {
      setPwError(t("profile.newPasswordTooShort"));
      return;
    }
    if (newPassword.length > 128) {
      setPwError(t("profile.newPasswordTooLong"));
      return;
    }
    if (newPassword !== confirmPassword) {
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
          description={t("profile.description")}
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
            <div className="flex items-center gap-4">
              <Avatar
                name={name || user?.name}
                color={avatarColor}
                size="lg"
                className="h-12 w-12 text-16"
              />
              <div className="min-w-0">
                <p className="truncate text-14 font-semibold text-primary">
                  {name || user?.name}
                </p>
                <p className="truncate text-12 text-tertiary">{user?.email}</p>
              </div>
            </div>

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
                hint={t("profile.emailHint")}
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
          description={t("profile.passwordDescription")}
          footer={
            <>
              <span className="text-12 text-tertiary">{t("profile.passwordFooter")}</span>
              <Button
                type="submit"
                variant="primary"
                size="sm"
                loading={changePasswordMutation.isPending}
              >
                <KeyRound className="h-3.5 w-3.5" />
                <span>{t("profile.updatePasswordButton")}</span>
              </Button>
            </>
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
            <Input
              id="new-password"
              type="password"
              label={t("profile.newPasswordLabel")}
              autoComplete="new-password"
              placeholder={t("profile.newPasswordPlaceholder")}
              minLength={8}
              maxLength={128}
              value={newPassword}
              onChange={(e) => {
                setNewPassword(e.target.value);
                setPwSuccess("");
              }}
              required
            />
            <Input
              id="confirm-password"
              type="password"
              label={t("profile.confirmPasswordLabel")}
              autoComplete="new-password"
              placeholder={t("profile.confirmPasswordPlaceholder")}
              value={confirmPassword}
              onChange={(e) => {
                setConfirmPassword(e.target.value);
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
