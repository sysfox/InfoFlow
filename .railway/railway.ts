import {
  defineRailway,
  github,
  postgres,
  project,
  redis,
  service,
  volume,
} from "railway/iac";

export default defineRailway(() => {
  const db = postgres("postgres");
  const cache = redis("redis");
  const data = volume("infoflow-data", {
    sizeMB: 5120,
  });

  const app = service("infoflow", {
    source: github("sysfox/InfoFlow", { branch: "master" }),
    build: {
      builder: "DOCKERFILE",
      dockerfilePath: "Dockerfile",
    },
    healthcheck: "/healthz",
    healthcheckTimeout: 120,
    deploy: {
      restartPolicyType: "ON_FAILURE",
      restartPolicyMaxRetries: 5,
    },
    volumeMounts: {
      "/app/data": data,
    },
    env: {
      INFOFLOW_DATABASE_URL: db.env.DATABASE_URL,
      INFOFLOW_REDIS_URL: cache.env.REDIS_URL,
      INFOFLOW_SIGNING_SECRET: {
        generator: '${{secret(64, "abcdef0123456789")}}',
        isSealed: true,
      },
      INFOFLOW_ALLOW_REGISTRATION: "false",
      INFOFLOW_COOKIE_SECURE: "true",
      INFOFLOW_SERVE_UI: "true",
      INFOFLOW_AUTO_MIGRATE: "true",
      INFOFLOW_UPLOAD_DIR: "/app/data/uploads",
      INFOFLOW_BACKUP_DIR: "/app/data/backups",
      INFOFLOW_REPORT_DIR: "/app/data/reports",
      INFOFLOW_AGENT_RELEASES_DIR: "/app/data/agent-releases",
      INFOFLOW_BACKUP_ENABLED: "true",
      INFOFLOW_BACKUP_INTERVAL: "24h",
      INFOFLOW_BACKUP_BEFORE_MIGRATE: "false",
      INFOFLOW_REPORT_ENABLED: "true",
      INFOFLOW_REPORT_INTERVAL: "1h",
      INFOFLOW_RATE_LIMIT_PER_MIN: "300",
    },
  });

  return project("infoflow", {
    variables: {
      ignore: ["RAILWAY_*", "PORT", "DATABASE_URL", "REDIS_URL"],
    },
    resources: [db, cache, data, app],
  });
});
