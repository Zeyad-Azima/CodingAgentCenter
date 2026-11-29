// Authored icon set: 16px grid, 1.5px stroke, round caps. One family only.
import type { SVGProps } from "react";

type P = SVGProps<SVGSVGElement> & { size?: number };

function I({ size = 16, children, ...rest }: P & { children: React.ReactNode }) {
  return (
    <svg width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5}
      strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" {...rest}>
      {children}
    </svg>
  );
}

export const IconOverview = (p: P) => <I {...p}><rect x="2" y="2" width="5" height="6" rx="1.2" /><rect x="9" y="2" width="5" height="3.5" rx="1.2" /><rect x="9" y="7.5" width="5" height="6.5" rx="1.2" /><rect x="2" y="10" width="5" height="4" rx="1.2" /></I>;
export const IconSessions = (p: P) => <I {...p}><path d="M3 4.5h10M3 8h10M3 11.5h6" /></I>;
export const IconDevices = (p: P) => <I {...p}><rect x="1.75" y="3" width="10" height="7" rx="1.2" /><path d="M4.5 13h4.5M6.75 10v3" /><rect x="11" y="6" width="3.5" height="7" rx="1" /></I>;
export const IconBackups = (p: P) => <I {...p}><ellipse cx="8" cy="3.75" rx="5.25" ry="1.75" /><path d="M2.75 3.75v8.5c0 .97 2.35 1.75 5.25 1.75s5.25-.78 5.25-1.75v-8.5" /><path d="M2.75 8c0 .97 2.35 1.75 5.25 1.75S13.25 8.97 13.25 8" /></I>;
export const IconJobs = (p: P) => <I {...p}><path d="M8 2.25A5.75 5.75 0 1 1 2.25 8" /><path d="M8 5v3l2 1.25" /><path d="M2.25 5.25V8H5" /></I>;
export const IconSettings = (p: P) => <I {...p}><circle cx="8" cy="8" r="2" /><path d="M8 1.75v1.5M8 12.75v1.5M14.25 8h-1.5M3.25 8h-1.5M12.42 3.58l-1.06 1.06M4.64 11.36l-1.06 1.06M12.42 12.42l-1.06-1.06M4.64 4.64 3.58 3.58" /></I>;
export const IconSearch = (p: P) => <I {...p}><circle cx="7" cy="7" r="4.25" /><path d="m10.25 10.25 3.25 3.25" /></I>;
export const IconChevron = (p: P) => <I {...p}><path d="m4.5 6.25 3.5 3.5 3.5-3.5" /></I>;
export const IconChevronRight = (p: P) => <I {...p}><path d="m6.25 4.5 3.5 3.5-3.5 3.5" /></I>;
export const IconUpload = (p: P) => <I {...p}><path d="M8 10.5V2.75M5 5.5l3-3 3 3" /><path d="M2.75 10v2a1.5 1.5 0 0 0 1.5 1.5h7.5a1.5 1.5 0 0 0 1.5-1.5v-2" /></I>;
export const IconRestore = (p: P) => <I {...p}><path d="M2.5 8a5.5 5.5 0 1 0 1.7-3.97" /><path d="M2.5 2.75v2.5H5" /><path d="M8 5.5V8l1.75 1" /></I>;
export const IconX = (p: P) => <I {...p}><path d="m4 4 8 8M12 4l-8 8" /></I>;
export const IconCheck = (p: P) => <I {...p}><path d="m3.5 8.25 3 3 6-6.5" /></I>;
export const IconCopy = (p: P) => <I {...p}><rect x="5.25" y="5.25" width="8" height="8" rx="1.5" /><path d="M10.75 5.25V4.25a1.5 1.5 0 0 0-1.5-1.5h-5a1.5 1.5 0 0 0-1.5 1.5v5a1.5 1.5 0 0 0 1.5 1.5h1" /></I>;
export const IconPlus = (p: P) => <I {...p}><path d="M8 3v10M3 8h10" /></I>;
export const IconAlert = (p: P) => <I {...p}><path d="M8 2.25 14.25 13H1.75L8 2.25Z" /><path d="M8 6.5v2.75M8 11.25v.01" /></I>;
export const IconInfo = (p: P) => <I {...p}><circle cx="8" cy="8" r="5.75" /><path d="M8 7.25V11M8 5v.01" /></I>;
export const IconCircleCheck = (p: P) => <I {...p}><circle cx="8" cy="8" r="5.75" /><path d="m5.5 8.1 1.7 1.7 3.3-3.5" /></I>;
export const IconCircleX = (p: P) => <I {...p}><circle cx="8" cy="8" r="5.75" /><path d="m6 6 4 4M10 6l-4 4" /></I>;
export const IconLoader = (p: P) => <I {...p}><path d="M8 2.25a5.75 5.75 0 1 0 5.75 5.75" /></I>;
export const IconArrowRight = (p: P) => <I {...p}><path d="M3 8h10M9.5 4.5 13 8l-3.5 3.5" /></I>;
export const IconTerminal = (p: P) => <I {...p}><rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.5" /><path d="m4.5 6.25 2 1.75-2 1.75M8.5 10h3" /></I>;
export const IconLinux = (p: P) => <I {...p}><path d="M8 2c-1.6 0-2.5 1.3-2.5 3 0 1.2-.3 2-1.2 3.2C3.4 9.4 3 10.6 3 11.6c0 1.4 2.2 2.4 5 2.4s5-1 5-2.4c0-1-.4-2.2-1.3-3.4-.9-1.2-1.2-2-1.2-3.2C10.5 3.3 9.6 2 8 2Z" /><path d="M7 5.5h.01M9 5.5h.01M7.25 7.25h1.5" /></I>;
export const IconApple = (p: P) => <I {...p}><path d="M10.6 8.6c0-1.4 1.1-2 1.2-2.1-.7-1-1.7-1.1-2-1.1-.9-.1-1.7.5-2.1.5-.5 0-1.1-.5-1.9-.5-1 0-1.9.6-2.4 1.5-1 1.8-.3 4.4.7 5.8.5.7 1 1.5 1.8 1.5.7 0 1-.5 1.9-.5s1.1.5 1.9.5c.8 0 1.3-.7 1.7-1.4.6-.8.8-1.6.8-1.6s-1.6-.6-1.6-2.6Z" /><path d="M9.2 4.3c.4-.5.7-1.2.6-1.8-.6 0-1.3.4-1.7.9-.4.4-.7 1.1-.6 1.8.6 0 1.3-.4 1.7-.9Z" /></I>;
export const IconBolt = (p: P) => <I {...p}><path d="M9 1.75 3.5 9H8l-1 5.25L12.5 7H8l1-5.25Z" /></I>;
export const IconShield = (p: P) => <I {...p}><path d="M8 1.75 2.75 3.75v4c0 3.1 2.2 5.4 5.25 6.5 3.05-1.1 5.25-3.4 5.25-6.5v-4L8 1.75Z" /><path d="m5.75 8 1.5 1.5 3-3" /></I>;
export const IconFolder = (p: P) => <I {...p}><path d="M1.75 4.25a1.5 1.5 0 0 1 1.5-1.5h2.9l1.5 1.75h5.1a1.5 1.5 0 0 1 1.5 1.5v6.25a1.5 1.5 0 0 1-1.5 1.5H3.25a1.5 1.5 0 0 1-1.5-1.5v-8Z" /></I>;
export const IconTrash = (p: P) => <I {...p}><path d="M2.75 4.25h10.5M6.25 4.25V2.75h3.5v1.5M4.25 4.25l.6 9h6.3l.6-9" /></I>;
export const IconPencil = (p: P) => <I {...p}><path d="M10.5 2.75 13.25 5.5 5.5 13.25H2.75V10.5l7.75-7.75Z" /></I>;
export const IconLogout = (p: P) => <I {...p}><path d="M6 13.25H3.75a1 1 0 0 1-1-1v-8.5a1 1 0 0 1 1-1H6M10.5 11 13.5 8l-3-3M13.5 8H6" /></I>;
export const IconCommand = (p: P) => <I {...p}><path d="M5.5 5.5h5v5h-5zM5.5 5.5V4a1.5 1.5 0 1 0-1.5 1.5h1.5ZM10.5 5.5V4A1.5 1.5 0 1 1 12 5.5h-1.5ZM5.5 10.5V12A1.5 1.5 0 1 1 4 10.5h1.5ZM10.5 10.5V12a1.5 1.5 0 1 0 1.5-1.5h-1.5Z" /></I>;
export const IconLogo = (p: P) => <I {...p} strokeWidth={1.8}><path d="M5.25 5.25 2.5 8l2.75 2.75M10.75 5.25 13.5 8l-2.75 2.75M9 3.75l-2 8.5" /></I>;
export const IconRefresh = (p: P) => <I {...p}><path d="M13.25 8A5.25 5.25 0 0 1 4 11.4M2.75 8A5.25 5.25 0 0 1 12 4.6" /><path d="M12.25 2.25v2.5h-2.5M3.75 13.75v-2.5h2.5" /></I>;
export const IconKey = (p: P) => <I {...p}><circle cx="5.5" cy="10.5" r="3" /><path d="m7.6 8.4 5.65-5.65M11 5l1.75 1.75M9.5 6.5l1.25 1.25" /></I>;
export const IconMonitor = (p: P) => <I {...p}><rect x="1.75" y="2.5" width="12.5" height="8.5" rx="1.25" /><path d="M5.5 13.75h5M8 11v2.75" /></I>;
export const IconDownload = (p: P) => <I {...p}><path d="M8 2.75v7.75M5 7.5l3 3 3-3" /><path d="M2.75 10v2a1.5 1.5 0 0 0 1.5 1.5h7.5a1.5 1.5 0 0 0 1.5-1.5v-2" /></I>;
export const IconMove = (p: P) => <I {...p}><path d="M9.5 2.75h2.25a1.5 1.5 0 0 1 1.5 1.5v7.5a1.5 1.5 0 0 1-1.5 1.5H9.5" /><path d="M2.5 8h7.25M7 5.25 9.75 8 7 10.75" /></I>;
export const IconDuplicate = (p: P) => <I {...p}><rect x="5.25" y="5.25" width="8" height="8" rx="1.5" /><path d="M10.75 5.25V4.25a1.5 1.5 0 0 0-1.5-1.5h-5a1.5 1.5 0 0 0-1.5 1.5v5a1.5 1.5 0 0 0 1.5 1.5h1" /><path d="M9.25 7.5v3.5M7.5 9.25H11" /></I>;
export const IconBook = (p: P) => <I {...p}><path d="M8 4.25C6.75 3.2 5 2.75 2.75 2.75v9.5c2.25 0 4 .45 5.25 1.5 1.25-1.05 3-1.5 5.25-1.5v-9.5c-2.25 0-4 .45-5.25 1.5Z" /><path d="M8 4.25v9.5" /></I>;
export const IconCloud = (p: P) => <I {...p}><path d="M4.5 12.75a2.75 2.75 0 0 1-.4-5.47A4 4 0 0 1 11.8 6a3.4 3.4 0 0 1 .2 6.75H4.5Z" /></I>;
export const IconLock = (p: P) => <I {...p}><rect x="3" y="7.25" width="10" height="6.5" rx="1.25" /><path d="M5.25 7.25V5.5a2.75 2.75 0 0 1 5.5 0v1.75" /></I>;
export const IconBell = (p: P) => <I {...p}><path d="M4 11.25V7a4 4 0 0 1 8 0v4.25l1.25 1.5H2.75L4 11.25Z" /><path d="M6.5 14h3" /></I>;
export const IconLayers = (p: P) => <I {...p}><path d="M8 2 1.75 5.25 8 8.5l6.25-3.25L8 2Z" /><path d="m1.75 8 6.25 3.25L14.25 8" /><path d="m1.75 10.75 6.25 3.25 6.25-3.25" /></I>;
export const IconSend = (p: P) => <I {...p}><path d="M13.75 2.25 7 9M13.75 2.25 9.5 13.75 7 9 2.25 6.5l11.5-4.25Z" /></I>;
