/* Check individual edges, never recursively traverse reference cycles. */
#include <hdf5.h>
#include <stdlib.h>
#include <string.h>

static void check(int ok) {
    if (!ok) exit(1);
}

static void targets(hid_t file, const char *path, size_t n, const char **names) {
    hid_t dataset = H5Dopen2(file, path, H5P_DEFAULT);
    hid_t space = H5Dget_space(dataset);
    check(H5Sget_simple_extent_npoints(space) == (hssize_t)n);
    hobj_ref_t *refs = calloc(n, sizeof(*refs));
    check(refs != NULL);
    check(H5Dread(dataset, H5T_STD_REF_OBJ, H5S_ALL, H5S_ALL, H5P_DEFAULT, refs) >= 0);
    for (size_t i = 0; i < n; i++) {
        if (names[i] == NULL) {
            hobj_ref_t zero = {0};
            check(memcmp(&refs[i], &zero, sizeof(zero)) == 0);
            continue;
        }
        hid_t obj = H5Rdereference2(dataset, H5P_DEFAULT, H5R_OBJECT, &refs[i]);
        H5O_info2_t actual, expected;
        int cmp;
        check(H5Oget_info3(obj, &actual, H5O_INFO_BASIC) >= 0);
        check(H5Oget_info_by_name3(file, names[i], &expected, H5O_INFO_BASIC, H5P_DEFAULT) >= 0);
        check(H5Otoken_cmp(file, &actual.token, &expected.token, &cmp) >= 0 && cmp == 0);
        check(H5Oclose(obj) >= 0);
    }
    free(refs);
    check(H5Sclose(space) >= 0);
    check(H5Dclose(dataset) >= 0);
}

int main(int argc, char **argv) {
    check(argc == 2);
    hid_t file = H5Fopen(argv[1], H5F_ACC_RDONLY, H5P_DEFAULT);
    const char *a[] = {"/z", "/a", "/", NULL, "/alias"};
    const char *z[] = {"/a"};
    targets(file, "/a", 5, a);
    targets(file, "/z", 1, z);
    check(H5Fclose(file) >= 0);
    return 0;
}
