import './styles';

import { useMemo, useState } from 'react';

import { Link, Redirect } from '../lib/router';
import { useSession } from '../lib/session';
import { createOrgApi } from '../org/api';
import { dataMode, mockRole } from '../org/mode';
import { withoutOrganization } from './notification-model';
import { FeedProvider } from './notifications';
import { NotificationList } from './screens/notifications';
import { useHxTheme } from './theme';
import { LayerCtx } from './ui';

// Installation requests and loose spaces can exist before the first organization has been created.
const StandaloneNotifications = () => {
  const { me } = useSession();
  const theme = useHxTheme();
  const api = useMemo(() => createOrgApi(dataMode(), mockRole()), []);
  const [layer, setLayer] = useState<HTMLDivElement | null>(null);
  const admin = me?.user.isAdmin === true;
  const owned = me?.spaces.filter((space) => space.role === 'owner').map((space) => space.id) ?? [];
  if (!admin && !owned.length) return <Redirect to="/hub" />;
  return (
    <div className="hx-root hb hd-host" data-hx-theme={theme}>
      <main className="nf-standalone">
        <Link to="/hub" className="hd-link">
          В хаб
        </Link>
        <LayerCtx.Provider value={layer}>
          <FeedProvider api={api} staff include={(n) => withoutOrganization(n, admin, owned)}>
            <NotificationList />
          </FeedProvider>
        </LayerCtx.Provider>
      </main>
      <div className="hxh-layer" ref={setLayer} />
    </div>
  );
};
export default StandaloneNotifications;
