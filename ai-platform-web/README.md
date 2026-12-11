# ai-platform-web

Interface web da Nexora (React + TypeScript + Vite).

```bash
pnpm install
pnpm dev          # http://localhost:5173, com proxy para a API em :8080
pnpm lint && pnpm typecheck && pnpm test && pnpm build
pnpm gen:api      # regenera src/services/api-types.ts a partir do OpenAPI
```

Observação: o TypeScript está na 6.0 porque o typescript-eslint ainda não
suporta a 7. O `openapi-typescript` declara TypeScript 5 como peer, mas gera
os tipos sem problemas com a 6.
