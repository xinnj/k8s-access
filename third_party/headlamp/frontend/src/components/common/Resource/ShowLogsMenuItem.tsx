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

import { useTranslation } from 'react-i18next';
import { useHistory } from 'react-router-dom';
import { KubeObject } from '../../../lib/k8s/KubeObject';
import Pod from '../../../lib/k8s/pod';
import { createRouteURL } from '../../../lib/router/createRouteURL';
import ActionButton from '../ActionButton';
import { isLoggableWorkload, launchWorkloadLogs } from './LogsButton';

export interface ShowLogsMenuItemProps {
  item: KubeObject;
  closeMenu: () => void;
}

/**
 * Row-menu entry for the logs of a pod or a pod-owning workload. Returning
 * null for other kinds lets every resource table share the same default row
 * actions without showing an entry that does nothing.
 */
export default function ShowLogsMenuItem({ item, closeMenu }: ShowLogsMenuItemProps) {
  const { t } = useTranslation(['translation']);
  const history = useHistory();

  if (Pod.isClassOf(item)) {
    return (
      <ActionButton
        buttonStyle="menu"
        description={t('translation|Show logs')}
        icon="mdi:file-document-box-outline"
        onClick={() => {
          closeMenu();
          const url = createRouteURL('Pod', {
            cluster: item.cluster,
            namespace: item.metadata.namespace,
            name: item.metadata.name,
          });
          if (url) {
            // PodDetails opens the log activity when it sees view=logs.
            history.push({ pathname: url, search: '?view=logs' });
          }
        }}
      />
    );
  }

  if (isLoggableWorkload(item)) {
    return (
      <ActionButton
        buttonStyle="menu"
        description={t('translation|Show logs')}
        icon="mdi:file-document-box-outline"
        onClick={() => {
          closeMenu();
          launchWorkloadLogs(item);
        }}
      />
    );
  }

  return null;
}
