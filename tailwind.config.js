/** @type {import('tailwindcss').Config} */
module.exports = {
  content: ["./templates/**/*.html"],
  theme: {
    extend: {
      colors: {
        emerald: {
          brand: "#009b4d",
          brandHover: "#00753a",
        },
      },
      boxShadow: {
        "2xs": "0 1px rgb(0 0 0 / 0.05)",
        xs: "0 1px 2px 0 rgb(0 0 0 / 0.05)",
      },
      backdropBlur: {
        xs: "2px",
      },
    },
  },
  safelist: [
    "from-slate-900",
    "via-emerald-950",
    "via-blue-950",
    "via-purple-950",
    "via-rose-950",
    "to-slate-900",
  ],
  plugins: [],
};
