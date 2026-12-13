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

import Box from '@mui/material/Box';
import Typography from '@mui/material/Typography';
import React from 'react';
import type { AppLogoProps } from './components/App/AppLogo';
import type { ClusterChooserProps } from './components/cluster/ClusterChooser';
import type { SidebarEntryProps } from './components/Sidebar';
import type { Route } from './lib/router/Route';
import {
  registerAppBarAction,
  registerAppLogo,
  registerClusterChooser,
  registerHomeSidebarEntryFilter,
  registerRouteFilter,
} from './plugin/registry';
import { DefaultAppBarAction, type AppBarAction } from './redux/actionButtonsSlice';

/**
 * Static replacement for Headlamp's cluster switcher.
 *
 * Manage is scoped to the clusters the portal granted the user, and the portal
 * already filters /config to them. Rendering the current cluster as a plain
 * label keeps the target visible without offering a switch action.
 */
export function K8sAccessClusterChooser(props: ClusterChooserProps) {
  const { cluster, selectedClusters } = props;
  const names =
    selectedClusters && selectedClusters.length > 0 ? selectedClusters : cluster ? [cluster] : [];
  const label = names.length > 0 ? names.join(', ') : 'Cluster';

  return (
    <Box
      component="span"
      data-testid="k8s-access-cluster-label"
      aria-label={`Cluster: ${label}`}
      sx={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: 1,
        minHeight: 32,
        paddingLeft: 1.5,
        paddingRight: 1.5,
        color: 'text.primary',
      }}
    >
      <Box
        component="span"
        aria-hidden="true"
        sx={{
          width: 8,
          height: 8,
          borderRadius: '50%',
          backgroundColor: '#1677ff',
          flexShrink: 0,
        }}
      />
      <Typography component="span" variant="body2" sx={{ fontWeight: 500 }}>
        {label}
      </Typography>
    </Box>
  );
}

/**
 * Neutral Manage mark: a blue rounded square with a white M plus the word
 * Manage. The small variant keeps only the mark for narrow layouts.
 */
export function K8sAccessLogo(props: AppLogoProps) {
  const { logoType = 'large', className, sx } = props;
  const sxList = Array.isArray(sx) ? sx : sx ? [sx] : [];

  return (
    <Box
      component="span"
      className={className}
      sx={[
        {
          display: 'inline-flex',
          alignItems: 'center',
          gap: 1,
          height: 32,
          color: 'text.primary',
        },
        ...sxList,
      ]}
    >
      <svg
        role="img"
        aria-label="Manage"
        width="32"
        height="32"
        viewBox="0 0 32 32"
        style={{ flexShrink: 0 }}
      >
        <rect width="32" height="32" rx="8" fill="#1677ff" />
        <path
          d="M8 23V9h3.3l4.7 6.9L20.7 9H24v14h-3.3v-8.5L16 21.4l-4.7-6.9V23H8Z"
          fill="#ffffff"
        />
      </svg>
      {logoType === 'large' && (
        <Typography component="span" sx={{ fontSize: '1.125rem', fontWeight: 600, lineHeight: 1 }}>
          Manage
        </Typography>
      )}
    </Box>
  );
}

/**
 * Headlamp's home sidebar exposes a Plugins settings entry. Manage runs with an
 * empty plugins directory and must not offer a plugin catalog or installer, so
 * remove that entry (the settings group itself stays).
 */
export function filterPluginSidebarEntry(entry: SidebarEntryProps): SidebarEntryProps | null {
  return entry.name === 'plugins' ? null : entry;
}

/**
 * Remove the plugin catalog and plugin detail routes. Without these routes a
 * direct URL cannot reach the plugin management screens.
 */
export function filterPluginRoute(route: Route): Route | null {
  if (route.path === '/settings/plugins' || route.path.startsWith('/settings/plugins/')) {
    return null;
  }
  return route;
}

/**
 * Controls the portal already owns. The cluster chooser repeats the workspace
 * crumb, and the account menu's logout would end the portal's own session.
 * Settings stays because it owns Headlamp's namespace and table preferences.
 */
const HIDDEN_APP_BAR_ACTIONS = new Set<string>([
  DefaultAppBarAction.CLUSTER,
  DefaultAppBarAction.USER,
]);

/** Remove the duplicated cluster and account controls from the Headlamp top bar. */
export function filterK8sAccessAppBarActions({
  actions,
}: {
  actions: AppBarAction[];
}): AppBarAction[] {
  return actions.filter((action) => !HIDDEN_APP_BAR_ACTIONS.has(action.id));
}

/**
 * Install the Manage branding and disable the plugin management surfaces.
 * Called once from the entry point, before the app renders.
 */
export function registerK8sAccessPlugin(): void {
  registerClusterChooser(K8sAccessClusterChooser);
  registerAppLogo(K8sAccessLogo);
  registerAppBarAction({
    id: 'k8s-access-app-bar',
    processor: filterK8sAccessAppBarActions,
  });
  registerHomeSidebarEntryFilter(filterPluginSidebarEntry);
  registerRouteFilter(filterPluginRoute);
}
