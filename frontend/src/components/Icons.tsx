import type { SVGProps } from 'react';

type IconProps = SVGProps<SVGSVGElement>;

export function BrandLogo(props: IconProps) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.75} aria-hidden="true" {...props}>
      <path strokeLinejoin="round" d="M6.5 4.5h8.25L18.5 8.25V18a1.5 1.5 0 0 1-1.5 1.5H6.5A1.5 1.5 0 0 1 5 18V6a1.5 1.5 0 0 1 1.5-1.5Z" />
      <path strokeLinecap="round" strokeLinejoin="round" d="M14.5 4.5V8.5h4" />
      <path strokeLinecap="round" strokeLinejoin="round" d="M9 12.25h5.5m0 0-1.75-1.75m1.75 1.75-1.75 1.75M14.5 15.5H9m0 0 1.75-1.75M9 15.5l1.75 1.75" />
    </svg>
  );
}

export function OverviewIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <rect x="3" y="3" width="6" height="6" rx="1.5" />
      <rect x="11" y="3" width="6" height="6" rx="1.5" />
      <rect x="3" y="11" width="6" height="6" rx="1.5" />
      <rect x="11" y="11" width="6" height="6" rx="1.5" />
    </svg>
  );
}

export function UsersIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <circle cx="8" cy="6.5" r="2.75" />
      <path strokeLinecap="round" d="M3 16a5 5 0 0 1 10 0" />
      <path strokeLinecap="round" d="M13.5 4.5a2.25 2.25 0 0 1 0 4.2M14.8 11.4A4.25 4.25 0 0 1 17.5 15.5" />
    </svg>
  );
}

export function LogsIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <rect x="3.5" y="3.5" width="13" height="13" rx="2" />
      <path strokeLinecap="round" d="M6.5 7.5h7M6.5 10.5h7M6.5 13.5h4.5" />
    </svg>
  );
}

export function OpsIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <rect x="3" y="3.5" width="14" height="5.5" rx="1.5" />
      <rect x="3" y="11" width="14" height="5.5" rx="1.5" />
      <circle cx="6.25" cy="6.25" r="0.75" fill="currentColor" stroke="none" />
      <circle cx="6.25" cy="13.75" r="0.75" fill="currentColor" stroke="none" />
      <path strokeLinecap="round" d="M10.5 6.25h3.5M10.5 13.75h3.5" />
    </svg>
  );
}

export function PlugIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <path strokeLinecap="round" strokeLinejoin="round" d="M8.25 11.75 11.75 8.25M10 6l1.75-1.75a2.65 2.65 0 1 1 3.75 3.75L13.75 9.75M6.25 10.25 4.5 12a2.65 2.65 0 1 0 3.75 3.75L10 14" />
    </svg>
  );
}

export function LogoutIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <path strokeLinecap="round" strokeLinejoin="round" d="M12.5 14.5 16.5 10l-4-4.5M16 10H7.5M10.5 3.5h-5A1.5 1.5 0 0 0 4 5v10a1.5 1.5 0 0 0 1.5 1.5h5" />
    </svg>
  );
}

export function ShieldCheckIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <path strokeLinejoin="round" d="M10 2.75 16 5.2v4.55c0 3.7-2.55 6.35-6 7.5-3.45-1.15-6-3.8-6-7.5V5.2l6-2.45Z" />
      <path strokeLinecap="round" strokeLinejoin="round" d="m7.5 10 1.75 1.75 3.5-3.5" />
    </svg>
  );
}

export function CopyIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <rect x="7" y="7" width="10" height="10" rx="2" />
      <path d="M13 7V5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2h2" />
    </svg>
  );
}

export function CheckIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={2} aria-hidden="true" {...props}>
      <path strokeLinecap="round" strokeLinejoin="round" d="m4.5 10.5 3.5 3.5 7.5-7.5" />
    </svg>
  );
}

export function EyeIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <path d="M2 10s3-5.5 8-5.5S18 10 18 10s-3 5.5-8 5.5S2 10 2 10Z" />
      <circle cx="10" cy="10" r="2.5" />
    </svg>
  );
}

export function EyeOffIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <path strokeLinecap="round" d="M3 3l14 14" />
      <path d="M8.5 4.7A8.3 8.3 0 0 1 10 4.5c5 0 8 5.5 8 5.5a14.4 14.4 0 0 1-2.6 3.3M5.3 7.2A14.2 14.2 0 0 0 2 10s3 5.5 8 5.5c1.3 0 2.5-.4 3.6-1" />
    </svg>
  );
}

export function MenuIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.8} aria-hidden="true" {...props}>
      <path strokeLinecap="round" d="M3.5 5.5h13M3.5 10h13M3.5 14.5h13" />
    </svg>
  );
}

export function CloseIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.8} aria-hidden="true" {...props}>
      <path strokeLinecap="round" d="m5 5 10 10M15 5 5 15" />
    </svg>
  );
}

export function RefreshIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <path strokeLinecap="round" strokeLinejoin="round" d="M16.5 4.5v4h-4" />
      <path strokeLinecap="round" d="M16 8.5A6.5 6.5 0 1 0 16.3 12" />
    </svg>
  );
}

export function KeyIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <circle cx="7" cy="11" r="3.5" />
      <path strokeLinecap="round" strokeLinejoin="round" d="M9.8 8.8 16.5 4v2.5M14 5.8l2 1.7" />
    </svg>
  );
}

export function AlertIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <path strokeLinejoin="round" d="M10 3.2 17.4 16H2.6L10 3.2Z" />
      <path strokeLinecap="round" d="M10 8v3.8M10 13.8h.01" />
    </svg>
  );
}

export function ExternalLinkIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.7} aria-hidden="true" {...props}>
      <path strokeLinecap="round" strokeLinejoin="round" d="M11.5 4.5h4v4M15.2 4.8 9 11" />
      <path strokeLinecap="round" d="M15.5 11.5v3a1.5 1.5 0 0 1-1.5 1.5H5.5A1.5 1.5 0 0 1 4 14.5V6a1.5 1.5 0 0 1 1.5-1.5h3" />
    </svg>
  );
}

export function MoreHorizontalIcon(props: IconProps) {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" aria-hidden="true" {...props}>
      <circle cx="4.5" cy="10" r="1.4" />
      <circle cx="10" cy="10" r="1.4" />
      <circle cx="15.5" cy="10" r="1.4" />
    </svg>
  );
}
