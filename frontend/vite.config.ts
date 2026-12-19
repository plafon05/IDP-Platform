import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [react()],
  build: {
    rolldownOptions: {
      preserveEntrySignatures: false,
      output: {
        strictExecutionOrder: true,
        codeSplitting: {
          // Keep shared dependencies in their own chunks instead of merging them into a component group.
          includeDependenciesRecursively: false,
          groups: [
            { name: 'react-runtime', test: /node_modules[\\/](react|react-dom|scheduler)[\\/]/ },
            { name: 'antd-table', test: /node_modules[\\/](rc-table|rc-pagination|antd[\\/]es[\\/](table|pagination))[\\/]/ },
            { name: 'antd-forms', test: /node_modules[\\/](rc-field-form|rc-select|rc-tree|rc-virtual-list|antd[\\/]es[\\/](form|select|tree))[\\/]/ },
            { name: 'antd-foundation', test: /node_modules[\\/](@ant-design|@rc-component|antd[\\/]es[\\/](theme|config-provider|style|_util))[\\/]/ },
          ],
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://localhost:8080',
      '/health': 'http://localhost:8080',
      '/ready': 'http://localhost:8080',
    },
  },
});
