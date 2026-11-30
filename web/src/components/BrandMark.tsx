export default function BrandMark({ size = 28 }: { size?: number }) {
  return (
    <svg
      className="brand-logo"
      width={size}
      height={size}
      viewBox="0 0 64 64"
      aria-hidden="true"
      focusable="false"
    >
      <path d="M32 4l24 9v17c0 15-10 25-24 30C18 55 8 45 8 30V13z" fill="#5b21b6" />
      <path
        d="M32 24l-10 13m10-13l10 13m-20 0h20"
        fill="none"
        stroke="#ffffff"
        strokeWidth="3"
        strokeLinecap="round"
      />
      <circle cx="32" cy="24" r="4.5" fill="#ffffff" />
      <circle cx="22" cy="37" r="4.5" fill="#ffffff" />
      <circle cx="42" cy="37" r="4.5" fill="#ffffff" />
    </svg>
  );
}
