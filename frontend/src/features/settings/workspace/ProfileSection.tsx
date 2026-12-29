import { useEffect, useState, type FormEvent } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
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
      setProfileSuccess("个人资料已更新。");
      queryClient.setQueryData(authQueryKeys.me, updated);
      void queryClient.invalidateQueries({ queryKey: ["workspace-members"] });
      void queryClient.invalidateQueries({ queryKey: ["project-members"] });
    },
    onError: (err) => {
      setProfileSuccess("");
      setProfileError(err instanceof ApiError ? err.message : "更新个人资料失败。");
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
      setPwSuccess("密码已修改，其他设备上的会话已自动失效。");
    },
    onError: (err) => {
      setPwSuccess("");
      if (err instanceof ApiError && err.code === "INVALID_CURRENT_PASSWORD") {
        setPwError("当前密码不正确，请重新输入。");
        return;
      }
      setPwError(err instanceof ApiError ? err.message : "修改密码失败。");
    },
  });

  const handleProfileSubmit = (e: FormEvent) => {
    e.preventDefault();
    setProfileError("");
    setProfileSuccess("");
    const trimmed = name.trim();
    if (!trimmed || trimmed.length > 120) {
      setProfileError("显示名称长度需在 1 到 120 个字符之间。");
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
      setPwError("请输入当前密码。");
      return;
    }
    if (newPassword.length < 8) {
      setPwError("新密码长度至少需要 8 位。");
      return;
    }
    if (newPassword.length > 128) {
      setPwError("新密码长度不能超过 128 位。");
      return;
    }
    if (newPassword !== confirmPassword) {
      setPwError("两次输入的新密码不一致。");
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
          title="个人资料"
          description="设置你在工作区与项目中显示的姓名和头像配色。"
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
                    重置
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
                  <span>保存资料</span>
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
                label="显示名称"
                value={name}
                maxLength={120}
                onChange={(e) => {
                  setName(e.target.value);
                  setProfileSuccess("");
                }}
                placeholder="你的姓名"
                required
              />
              <Input
                id="profile-email"
                label="邮箱地址"
                value={user?.email ?? ""}
                disabled
                hint="邮箱用于登录账号，暂不支持自助修改。"
              />
            </div>

            <ColorSwatchPicker
              label="头像配色"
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
          title="修改密码"
          description="为了账号安全，修改密码后将吊销所有其他设备上的登录会话。"
          footer={
            <>
              <span className="text-12 text-tertiary">密码长度需在 8 到 128 位之间</span>
              <Button
                type="submit"
                variant="primary"
                size="sm"
                loading={changePasswordMutation.isPending}
              >
                <KeyRound className="h-3.5 w-3.5" />
                <span>更新密码</span>
              </Button>
            </>
          }
        >
          <div className="max-w-md space-y-4">
            <Input
              id="current-password"
              type="password"
              label="当前密码"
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
              label="新密码"
              autoComplete="new-password"
              placeholder="至少 8 位字符"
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
              label="确认新密码"
              autoComplete="new-password"
              placeholder="再次输入新密码"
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
