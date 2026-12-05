import { defineConfig } from 'vitest/config';

// Two named projects with their own dir, plus one project tc cannot cache.
// `shared` belongs to both dirs, so it runs twice: alpha defines the flag it expects,
// beta defines another, and the same file fails there.
// The file is not named vitest.config.*: a suite that does not pass --config must not
// hash it, or editing it would invalidate every unrelated test.
export default defineConfig({
  test: {
    projects: [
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
