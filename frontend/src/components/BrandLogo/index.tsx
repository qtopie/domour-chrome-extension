import { useId } from "react";

export interface BrandLogoProps {
  /** Height of the icon mark in pixels (default 26). */
  size?: number;
  /** Show the "Domour Copilot" wordmark alongside the icon (default true). */
  showWordmark?: boolean;
  /** Optional subtitle shown next to the wordmark (e.g. "Extension"). */
  badge?: string;
  className?: string;
}

export function BrandMark({
  size = 26,
  className,
}: {
  size?: number;
  className?: string;
}) {
  const uid = useId().replace(/:/g, "");
  const gradId = `dc-mark-grad-${uid}`;

  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 128 128"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      className={className ? `brand-mark ${className}` : "brand-mark"}
    >
      <defs>
        <linearGradient
          id={gradId}
          x1="68.07"
          y1="22.43"
          x2="105.57"
          y2="59.93"
          gradientUnits="userSpaceOnUse"
        >
          <stop offset="0%" style={{ stopColor: "var(--brand-grad-start)" }} />
          <stop offset="100%" style={{ stopColor: "var(--brand-grad-end)" }} />
        </linearGradient>
      </defs>
      <path
        d="M 51.90 45.66 L 31.55 51.11 A 10.20 10.20 0 0 0 24.34 58.33 L 18.33 80.76 A 10.20 10.20 0 0 0 20.97 90.61 L 37.39 107.03 A 10.20 10.20 0 0 0 47.24 109.67 L 69.67 103.66 A 10.20 10.20 0 0 0 76.89 96.45 L 82.34 76.10"
        stroke="var(--brand-hex-stroke)"
        strokeWidth="8.2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path
        d="M 100.48 22.87 A 5.60 5.60 0 0 1 105.13 27.52 L 108.46 48.51 A 5.60 5.60 0 0 1 105.47 54.38 L 86.53 64.03 A 5.60 5.60 0 0 1 80.03 63.00 L 65.00 47.97 A 5.60 5.60 0 0 1 63.97 41.47 L 73.62 22.53 A 5.60 5.60 0 0 1 79.49 19.54 Z"
        fill={`url(#${gradId})`}
      />
    </svg>
  );
}

export default function BrandLogo({
  size = 26,
  showWordmark = true,
  badge,
  className,
}: BrandLogoProps) {
  const fontSize = Math.max(13, Math.round(size * 0.58));

  return (
    <span
      className={className ? `brand-logo ${className}` : "brand-logo"}
      aria-label="Domour Copilot"
      style={{ gap: Math.max(6, Math.round(size * 0.28)) }}
    >
      <BrandMark size={size} />
      {showWordmark && (
        <span className="brand-wordmark" style={{ fontSize }}>
          <span className="brand-wordmark-primary">Domour</span>
          <span className="brand-wordmark-accent">Copilot</span>
        </span>
      )}
      {badge && <span className="brand-badge">{badge}</span>}
    </span>
  );
}
