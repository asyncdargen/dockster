// Шаблоны compose-файлов и отдельных сервисов для конструктора

export interface ComposeTemplate {
  key: string
  label: string
  compose: string
}

export const STACK_TEMPLATES: ComposeTemplate[] = [
  {
    key: 'empty',
    label: 'Пустой',
    compose: 'services:\n  app:\n    image: nginx:alpine\n    restart: unless-stopped\n',
  },
  {
    key: 'nginx',
    label: 'nginx',
    compose:
      'services:\n  web:\n    image: nginx:alpine\n    restart: unless-stopped\n    ports:\n      - "8080:80"\n',
  },
  {
    key: 'postgres',
    label: 'PostgreSQL',
    compose:
      'services:\n  db:\n    image: postgres:16-alpine\n    restart: unless-stopped\n' +
      '    environment:\n      POSTGRES_PASSWORD: change-me\n      POSTGRES_DB: app\n' +
      '    volumes:\n      - pgdata:/var/lib/postgresql/data\n' +
      '    healthcheck:\n      test: ["CMD-SHELL", "pg_isready -U postgres"]\n' +
      '      interval: 10s\n      retries: 5\n\nvolumes:\n  pgdata:\n',
  },
  {
    key: 'redis',
    label: 'Redis',
    compose:
      'services:\n  cache:\n    image: redis:7-alpine\n    restart: unless-stopped\n' +
      '    command: redis-server --appendonly yes\n' +
      '    volumes:\n      - redisdata:/data\n\nvolumes:\n  redisdata:\n',
  },
]

/** Заготовки отдельных сервисов для GUI-редактора. */
export const SERVICE_TEMPLATES: Record<string, { name: string; body: Record<string, unknown> }> = {
  empty: {
    name: 'service',
    body: { image: 'alpine:latest', restart: 'unless-stopped' },
  },
  nginx: {
    name: 'web',
    body: {
      image: 'nginx:alpine',
      restart: 'unless-stopped',
      ports: ['8080:80'],
    },
  },
  postgres: {
    name: 'db',
    body: {
      image: 'postgres:16-alpine',
      restart: 'unless-stopped',
      environment: { POSTGRES_PASSWORD: 'change-me', POSTGRES_DB: 'app' },
      volumes: ['pgdata:/var/lib/postgresql/data'],
      healthcheck: {
        test: ['CMD-SHELL', 'pg_isready -U postgres'],
        interval: '10s',
        retries: 5,
      },
    },
  },
  redis: {
    name: 'cache',
    body: {
      image: 'redis:7-alpine',
      restart: 'unless-stopped',
      command: 'redis-server --appendonly yes',
      volumes: ['redisdata:/data'],
    },
  },
}

export const SERVICE_TEMPLATE_OPTIONS = [
  { value: 'empty', label: 'Пустой' },
  { value: 'nginx', label: 'nginx' },
  { value: 'postgres', label: 'PostgreSQL' },
  { value: 'redis', label: 'Redis' },
]
