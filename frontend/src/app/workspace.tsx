import { useEffect, useState, type ReactNode } from 'react';
import { Avatar, Button, Drawer, Tag } from 'antd';
import { LogOut, Menu } from 'lucide-react';
import { Link, NavLink, useLocation, useNavigationType } from 'react-router-dom';
import { areas, type Area, type NavigationItem } from './navigation';

export function Brand() {
  return <div className="brand"><span className="brand-mark" aria-hidden="true">ID</span><strong>IDP Platform</strong></div>;
}

export function WorkspaceShell({ name, navigation, current, notifications, logout, children }: {
  name: string; navigation: NavigationItem[]; current?: NavigationItem; notifications: ReactNode; logout: () => void; children: ReactNode;
}) {
  const [drawer, setDrawer] = useState(false);
  const { pathname } = useLocation();
  const navigationType = useNavigationType();
  const title = current?.title;
  const initials = name.trim().split(/\s+/).slice(0, 2).map(part => part[0]).join('').toLocaleUpperCase('ru');
  useEffect(() => {
    document.title = title ? title + ' · IDP Platform' : 'IDP Platform';
    if (navigationType !== 'POP') window.scrollTo(0, 0);
  }, [title, pathname, navigationType]);

  function navigationMenu(mobile: boolean) {
    return <nav aria-label="Разделы приложения">{(Object.entries(areas) as [Area, string][]).map(([area, label]) => {
      const items = navigation.filter(item => item.area === area);
      return items.length > 0 && <div className="nav-group" key={area}>
        <div className="nav-label">{label}</div>
        {items.map(({ section, title }) => <NavLink className="nav-link" key={section.id} to={section.path}
          onClick={() => { if (mobile) setDrawer(false); }}>
          <section.icon size={18} strokeWidth={1.8} aria-hidden="true" /><span>{title}</span>
        </NavLink>)}
      </div>;
    })}</nav>;
  }

  return <div className="workspace">
    <a className="skip-link" href="#workspace-content">Перейти к содержимому</a>
    <aside className="workspace-sidebar">
      <Link to="/profile" aria-label="IDP Platform"><Brand /></Link>
      {navigationMenu(false)}
      <Button className="logout-button" type="text" icon={<LogOut size={17} />} onClick={logout}>Выйти</Button>
    </aside>
    <Drawer open={drawer} title={<Brand />} placement="left" width={288} onClose={() => setDrawer(false)}>
      {navigationMenu(true)}
      <Button className="logout-button" type="text" icon={<LogOut size={17} />} onClick={logout}>Выйти</Button>
    </Drawer>
    <div className="workspace-main">
      <header className="workspace-header">
        <Button className="workspace-menu" type="text" aria-label="Открыть меню" icon={<Menu size={22} />} onClick={() => setDrawer(true)} />
        <div className="workspace-crumb">
          {current && <><span>{areas[current.area]}</span><span aria-hidden="true">/</span></>}
          <strong>{current?.title || 'IDP Platform'}</strong>
        </div>
        <div className="workspace-account">
          {notifications}
          <Link className="account-link" to="/profile" aria-label={'Мой профиль · ' + name}>
            <Avatar size={34}>{initials}</Avatar><span>{name}</span>
          </Link>
        </div>
      </header>
      <main id="workspace-content" className="workspace-content" tabIndex={-1}>{children}</main>
    </div>
  </div>;
}

export function PageHeading({ title, area = 'personal', description, action }: {
  title: string; area?: Area; description?: string; action?: ReactNode;
}) {
  return <header className={'page-heading page-heading--' + area}>
    <div><h1>{title}</h1>{description && <p>{description}</p>}</div>
    {action && <div className="page-heading-actions">{action}</div>}
  </header>;
}

export function StatusTag({ value, children }: { value: string; children: ReactNode }) {
  const color = {
    active: 'blue', completed: 'green', on_review: 'gold', cancelled: 'red', blocked: 'red',
    in_progress: 'blue', changes_requested: 'orange', draft: 'default', not_started: 'default',
  }[value] ?? 'default';
  return <Tag color={color}>{children}</Tag>;
}
