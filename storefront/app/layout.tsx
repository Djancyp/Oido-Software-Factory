import { Instrument_Sans } from "next/font/google";

import "./globals.css";

const instrument = Instrument_Sans({
  subsets: ["latin"],
  variable: "--font-instrument",
  display: "swap",
});

export const metadata = {
  title: "Oido Software Factory",
  description: "Describe a change. Oido works on a branch in your repo and opens a pull request for you to review.",
};

export default function RootLayout({ children }: LayoutProps<"/">) {
  return (
    <html lang="en" className={instrument.variable}>
      <body className="antialiased">{children}</body>
    </html>
  );
}
