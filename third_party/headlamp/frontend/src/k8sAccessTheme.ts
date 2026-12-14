/*
 * Copyright 2025 The Kubernetes Authors
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import './k8sAccessTheme.css';
import type { AppTheme } from './lib/AppTheme';
import { registerAppTheme } from './plugin/registry';

/**
 * Name the portal proxy forces through Headlamp's /config (forceTheme and
 * defaultLightTheme). Keep this in sync with manageForcedTheme in
 * internal/portal/manage_proxy.go.
 */
export const K8S_ACCESS_THEME_NAME = 'k8s-access';

/**
 * Portal-aligned Headlamp theme.
 *
 * This is a built-in patch, not a plugin: the Manage sidecar runs with an empty
 * plugins directory. The mapping follows the portal's Ant Design tokens so the
 * embedded view uses the same design family as the rest of the portal.
 */
export const k8sAccessTheme: AppTheme = {
  name: K8S_ACCESS_THEME_NAME,
  base: 'light',
  primary: '#1677ff',
  secondary: '#52c41a',
  text: { primary: '#1f2329' },
  link: { color: '#1677ff' },
  background: { default: '#f5f5f5', surface: '#ffffff', muted: '#fafafa' },
  sidebar: {
    background: '#ffffff',
    color: '#4b5563',
    selectedBackground: '#e8f1ff',
    selectedColor: '#0958d9',
    actionBackground: '#f2f4f7',
  },
  navbar: { background: '#ffffff', color: '#1f2329' },
  terminal: {
    background: '#fbfcfd',
    foreground: '#1f2329',
    cursor: '#1677ff',
    ansi: {
      // The upstream light palette's yellow (#c4a000) has only ~2.4:1 contrast on
      // this surface; use a darker amber so WARN tokens stay readable.
      yellow: '#b45309',
      brightYellow: '#b45309',
      // Timestamp/debug gray: slightly muted from body text but still ~4.6:1.
      brightBlack: '#64748b',
    },
  },
  radius: 8,
  buttonTextTransform: 'none',
  fontFamily: [
    '-apple-system',
    'BlinkMacSystemFont',
    'Segoe UI',
    'Roboto',
    'Helvetica',
    'Arial',
    'sans-serif',
  ],
};

/** Register the portal theme with Headlamp. Called once from the entry point. */
export function registerK8sAccessTheme(): void {
  registerAppTheme(k8sAccessTheme);
}
