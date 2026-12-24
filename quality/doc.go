// Package quality estimates, from decoded pixels alone, which of several
// versions of one picture looks best, whatever their formats.
//
// It looks for the lattice an earlier JPEG-like quantisation leaves in the DCT
// coefficients, including in lossless files and in re-saves, and for the fine
// detail that the dimensions of a picture promise: enlarged and blurred copies
// lack it. High frequencies alone never make a picture win, because
// sharpening, noise and grain make them too.
//
// Every answer is an estimate, never a proof, and weak evidence gives an
// explicit uncertain verdict. Flat, tiny, dark and synthetic pictures
// (screenshots, line art) are not judged.
package quality
