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
import AuthVisible from './AuthVisible';

export interface PodExecMenuItemProps {
  item: KubeObject;
  closeMenu: () => void;
}

/**
 * Row-menu entry for a pod's terminal. PodDetails opens the exec activity when
 * it sees view=exec, so the menu only has to navigate to the pod and ask for it.
 */
export default function PodExecMenuItem({ item, closeMenu }: PodExecMenuItemProps) {
  const { t } = useTranslation(['translation']);
  const history = useHistory();

  if (!Pod.isClassOf(item)) {
    return null;
  }

  return (
    <AuthVisible item={item} authVerb="create" subresource="exec">
      <ActionButton
        buttonStyle="menu"
        description={t('translation|Terminal / Exec')}
        icon="mdi:console"
        onClick={() => {
          closeMenu();
          const url = createRouteURL('Pod', {
            cluster: item.cluster,
            namespace: item.metadata.namespace,
            name: item.metadata.name,
          });
          if (url) {
            history.push({ pathname: url, search: '?view=exec' });
          }
        }}
      />
    </AuthVisible>
  );
}
