import { defineConfig } from 'vite';
import { viteSingleFile } from 'vite-plugin-singlefile';

export default defineConfig({
  plugins: [viteSingleFile()],
  build: {
    outDir: '../internal/mcpserver/ui',
    emptyOutDir: true,
    target: 'es2022',
  },
});
