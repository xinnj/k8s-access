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

import { configureStore } from '@reduxjs/toolkit';
import { render, screen } from '@testing-library/react';
import React from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { applyBackendThemeConfig } from './components/App/themeSlice';
import reducers from './redux/reducers/reducers';
import { TestContext } from './test';

let activeStore: any;

vi.mock('./redux/stores/store', () => {
  return {
    default: {
      dispatch: (action: any) => activeStore.dispatch(action),
      getState: () => activeStore.getState(),
      subscribe: (listener: any) => activeStore.subscribe(listener),
    },
  };
});

import { K8sAccessClusterChooser, K8sAccessLogo, registerK8sAccessPlugin } from './k8sAccessPlugin';
import { K8S_ACCESS_THEME_NAME, k8sAccessTheme, registerK8sAccessTheme } from './k8sAccessTheme';

beforeEach(() => {
  localStorage.clear();
  delete (localStorage as any).headlampThemePreference;
  activeStore = configureStore({ reducer: reducers });
});

describe('k8s-access theme', () => {
  it('registers the forced theme with the approved mapping', () => {
    registerK8sAccessTheme();

    const registered = activeStore
      .getState()
      .theme.appThemes.find((theme: { name: string }) => theme.name === K8S_ACCESS_THEME_NAME);

    expect(registered).toMatchObject({
      name: 'k8s-access',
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
      radius: 8,
      buttonTextTransform: 'none',
    });
    expect(k8sAccessTheme.fontFamily).toContain('-apple-system');
  });

  it('becomes the active theme when the backend forces it', () => {
    registerK8sAccessTheme();
    activeStore.dispatch(applyBackendThemeConfig({ forceTheme: K8S_ACCESS_THEME_NAME }));

    expect(activeStore.getState().theme.name).toBe(K8S_ACCESS_THEME_NAME);
  });
});

describe('k8s-access cluster label', () => {
  it('renders the current cluster name as a static label', () => {
    const clickHandler = vi.fn();

    render(
      <TestContext store={activeStore}>
        <K8sAccessClusterChooser cluster="team-a" clickHandler={clickHandler} />
      </TestContext>
    );

    expect(screen.getByText('team-a')).toBeInTheDocument();
    expect(clickHandler).not.toHaveBeenCalled();
    expect(screen.queryByRole('button')).not.toBeInTheDocument();
  });

  it('shows every selected cluster without a switcher', () => {
    render(
      <TestContext store={activeStore}>
        <K8sAccessClusterChooser
          cluster="team-a"
          selectedClusters={['team-a', 'team-b']}
          clickHandler={vi.fn()}
        />
      </TestContext>
    );

    expect(screen.getByText('team-a, team-b')).toBeInTheDocument();
    expect(screen.queryByRole('button')).not.toBeInTheDocument();
  });
});

describe('k8s-access logo', () => {
  it('renders the Manage word mark for the large logo', () => {
    render(
      <TestContext store={activeStore}>
        <K8sAccessLogo logoType="large" />
      </TestContext>
    );

    expect(screen.getByText('Manage')).toBeInTheDocument();
    expect(screen.getByRole('img', { name: 'Manage' })).toBeInTheDocument();
  });
});

describe('plugin removal', () => {
  it('registers the chooser, the logo and the plugin filters', () => {
    registerK8sAccessPlugin();

    const state = activeStore.getState();
    expect(state.ui.clusterChooserButtonComponent).toBe(K8sAccessClusterChooser);
    expect(state.theme.logo).toBe(K8sAccessLogo);
    expect(state.sidebar.homeFilters).toHaveLength(1);
    expect(state.routes.routeFilters).toHaveLength(1);
  });

  it('removes the plugin settings sidebar entry only', () => {
    registerK8sAccessPlugin();
    const filter = activeStore.getState().sidebar.homeFilters[0];

    expect(filter({ name: 'plugins', label: 'Plugins', url: '/settings/plugins' })).toBeNull();
    expect(
      filter({ name: 'settingsGeneral', label: 'General', url: '/settings/general' })
    ).not.toBeNull();
  });

  it('removes the plugin catalog and plugin detail routes only', () => {
    registerK8sAccessPlugin();
    const filter = activeStore.getState().routes.routeFilters[0];

    expect(filter({ path: '/settings/plugins' })).toBeNull();
    expect(filter({ path: '/settings/plugins/my-plugin/directory' })).toBeNull();
    expect(filter({ path: '/settings/general' })).not.toBeNull();
  });
});
