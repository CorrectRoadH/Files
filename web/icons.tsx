import type { Component } from 'solid-js';
import { Dynamic } from 'solid-js/web';
import {
  Activity,
  Archive,
  BookOpen,
  Box,
  Boxes,
  Cloud,
  Copy,
  Database,
  Disc,
  FileCheck2,
  FileText,
  Film,
  Folder,
  FolderLock,
  FolderOpen,
  Globe,
  HardDrive,
  Image,
  KeyRound,
  Layers,
  Lock,
  Network,
  Palette,
  Pencil,
  Puzzle,
  Search,
  Server,
  Shield,
  ShieldCheck,
  Sparkles,
  Tag,
  Terminal,
  Usb,
  Wrench,
} from 'lucide-solid';

type IconComponent = Component<{ class?: string }>;

export const PLUGIN_ICONS: Record<string, IconComponent> = {
  activity: Activity,
  archive: Archive,
  'book-open': BookOpen,
  box: Box,
  boxes: Boxes,
  cloud: Cloud,
  copy: Copy,
  database: Database,
  disc: Disc,
  edit: Pencil,
  'file-check': FileCheck2,
  'file-text': FileText,
  film: Film,
  folder: Folder,
  'folder-lock': FolderLock,
  'folder-open': FolderOpen,
  globe: Globe,
  'hard-drive': HardDrive,
  image: Image,
  key: KeyRound,
  layers: Layers,
  lock: Lock,
  network: Network,
  palette: Palette,
  puzzle: Puzzle,
  search: Search,
  server: Server,
  shield: Shield,
  'shield-check': ShieldCheck,
  sparkles: Sparkles,
  tag: Tag,
  terminal: Terminal,
  usb: Usb,
  wrench: Wrench,
};

export const MOUNT_ICON_CHOICES: { id: string; label: string }[] = [
  { id: 'server', label: '服务器 / NAS' },
  { id: 'hard-drive', label: '磁盘' },
  { id: 'cloud', label: '云存储' },
  { id: 'database', label: '对象存储 / 数据库' },
  { id: 'globe', label: '网络 / WebDAV' },
  { id: 'network', label: '局域网' },
  { id: 'shield', label: '加密盾牌' },
  { id: 'shield-check', label: '已解锁盾牌' },
  { id: 'lock', label: '锁' },
  { id: 'folder-lock', label: '加密文件夹' },
  { id: 'key', label: '密钥' },
  { id: 'folder', label: '文件夹' },
  { id: 'archive', label: '归档' },
  { id: 'disc', label: '镜像 / 光盘' },
  { id: 'usb', label: '外接设备' },
  { id: 'box', label: '容器' },
];

export function resolveIconComponent(name?: string, fallback: IconComponent = Puzzle): IconComponent {
  if (name && Object.prototype.hasOwnProperty.call(PLUGIN_ICONS, name)) {
    return PLUGIN_ICONS[name];
  }
  return fallback;
}

export function PluginIcon(props: {
  name?: string;
  fallback?: string;
  class?: string;
}) {
  return (
    <Dynamic
      component={resolveIconComponent(props.name, resolveIconComponent(props.fallback, Puzzle))}
      class={props.class}
    />
  );
}
