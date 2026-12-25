import globals from 'globals';

export default [
  {
    ignores: [
      '**/node_modules/**',
      '**/dist/**',
      'backend/internal/web/public/**',
      'web/public/**',
    ],
  },
  {
    languageOptions: {
      globals: {
        ...globals.browser,
        ...globals.node,
      },
    },
    rules: {
      semi: [1, 'always'],
      'no-const-assign': 2,
      'no-duplicate-imports': 2,
      'no-dupe-keys': 2,
      'no-undef': 2,
      'no-unused-vars': 1,
      'no-console': 1,
      'no-var': 1,
    },
  },
];
