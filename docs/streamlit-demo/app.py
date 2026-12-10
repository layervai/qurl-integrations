import streamlit as st

st.title("Release review")
st.write("Compare successful checks for two sample builds.")

checks = {"Baseline": (18, 20), "Candidate": (20, 20)}
build = st.radio("Build", list(checks), horizontal=True)
passed, total = checks[build]
st.metric("Passing checks", f"{passed} / {total}")
