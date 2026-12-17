export default {
  output: "standalone",
  // next dev blocks dev assets/HMR from non-localhost hosts; allow the Traefik domain
  allowedDevOrigins: process.env.DOMAIN ? [process.env.DOMAIN] : [],
};
