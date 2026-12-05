import { defineConfig } from 'vitest/config';

// Vitest 3 takes the project list from test.workspace. test.projects is Vitest 4.
// The file is not named vitest.config.* so a suite that does not pass --config ignores it.
export default defineConfig({
  test: {
    workspace: [
      {
        test: {
          name: 'alpha',
          dir: './projects/alpha',
          include: ['**/*.test.ts', '../shared/**/*.test.ts'],
          setupFiles: ['./projects/alpha/setup.ts'],
          env: { TC_PROJECT_SETUP: 'alpha' },
        },
        define: { __TC_PROJECT__: '"alpha"' },
      },
      {
        test: {
          name: 'beta',
          dir: './projects/beta',
          include: ['**/*.test.ts', '../shared/**/*.test.ts'],
        },
        define: { __TC_PROJECT__: '"beta"' },
      },
      {
        test: {
          name: 'shuffled',
          dir: './projects/shuffled',
          include: ['**/*.test.ts'],
          sequence: { shuffle: true },
        },
      },
    ],
  },
});
